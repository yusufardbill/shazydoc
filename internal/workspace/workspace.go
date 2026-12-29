// Package workspace serves shared workspaces (M4, Pro Team): create, rename
// and delete a workspace, invite members by email, change roles, remove
// members, and read the workspace's audit log.
//
// Roles are owner, editor and viewer. Every handler loads the caller's role
// from the database in the transaction that does the work, and never trusts
// a workspace id or role sent by the client (docs/architecture/security-baseline.md §1C). Plan limits
// are enforced here too: only Pro Team (max. 10 members) and Enterprise can
// invite or change roles. Billing (M5) will set the plan; until then it is
// set when the workspace is created.
package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/core"
	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/ratelimit"
)

// Plans (docs/architecture/stack.md §3C).
const (
	PlanFree          = "free"
	PlanProIndividual = "pro_individual"
	PlanProTeam       = "pro_team"
	PlanEnterprise    = "enterprise"
)

// Who may make share links (workspaces.share_role).
const (
	ShareOwners  = "owner"
	ShareEditors = "editor"
)

// Roles.
const (
	RoleOwner  = "owner"
	RoleEditor = "editor"
	RoleViewer = "viewer"
)

var rank = map[string]int{RoleViewer: 1, RoleEditor: 2, RoleOwner: 3}

// Limits.
const (
	TeamMembers      = 10   // Pro Team: active members, owner included, plus pending invites
	EnterpriseMember = 1000 // sanity cap until Enterprise gets custom limits
	MaxOwned         = 3    // workspaces a user can own
	MaxMemberships   = 20   // workspaces a user can belong to
	InviteTTL        = 14 * 24 * time.Hour
	maxNameRunes     = 80
)

// MemberLimit is how many members (owner included) a plan allows, and
// whether it allows inviting members and changing roles at all.
func MemberLimit(plan string) (limit int, invites bool) {
	switch plan {
	case PlanProTeam:
		return TeamMembers, true
	case PlanEnterprise:
		return EnterpriseMember, true
	default:
		// Free and Pro Individual are one person, no RBAC.
		return 1, false
	}
}

// Config wires the handler to the rest of the app.
type Config struct {
	Auth identity.Authenticator
	// CanSync reports whether the caller's plan includes cloud sync
	// (workspace notes live in the cloud, so creating one needs it).
	CanSync func(ctx context.Context, id identity.Identity) (bool, error)
	// TeamPlan returns the plan a new workspace of the caller gets
	// (pro_team or enterprise), or "" when the caller's plan has no shared
	// workspaces. Set by billing (M5). When nil, TeamAllowed and CanSync
	// decide and new workspaces get pro_team.
	TeamPlan func(ctx context.Context, id identity.Identity) (string, error)
	// TeamAllowed reports whether the caller may create a Pro Team
	// workspace (only used when TeamPlan is nil).
	TeamAllowed func(id identity.Identity) bool
	// Mail sends a plain-text email (invites). It may be nil.
	Mail      func(ctx context.Context, to, subject, text string) error
	PublicURL string
	Log       *slog.Logger
}

// Handler serves /api/workspaces and /api/invites.
type Handler struct {
	cfg      Config
	store    *Store
	mux      *http.ServeMux
	readRL   *ratelimit.Limiter
	writeRL  *ratelimit.Limiter
	inviteRL *ratelimit.Limiter
	now      func() time.Time
}

// New builds the handler.
func New(pool *pgxpool.Pool, cfg Config) *Handler {
	if cfg.TeamAllowed == nil {
		cfg.TeamAllowed = func(identity.Identity) bool { return true }
	}
	h := &Handler{
		cfg:      cfg,
		store:    &Store{db: pool},
		mux:      http.NewServeMux(),
		readRL:   ratelimit.New(120, time.Minute),
		writeRL:  ratelimit.New(30, time.Minute),
		inviteRL: ratelimit.New(30, time.Hour),
		now:      time.Now,
	}
	m := h.mux
	m.HandleFunc("GET /api/workspaces", h.handleList)
	m.HandleFunc("POST /api/workspaces", h.handleCreate)
	m.HandleFunc("PATCH /api/workspaces/{ws}", h.handleRename)
	m.HandleFunc("DELETE /api/workspaces/{ws}", h.handleDelete)
	m.HandleFunc("GET /api/workspaces/{ws}/members", h.handleMembers)
	m.HandleFunc("POST /api/workspaces/{ws}/invites", h.handleInvite)
	m.HandleFunc("DELETE /api/workspaces/{ws}/invites/{invite}", h.handleRevokeInvite)
	m.HandleFunc("PATCH /api/workspaces/{ws}/members/{user}", h.handleChangeRole)
	m.HandleFunc("DELETE /api/workspaces/{ws}/members/{user}", h.handleRemove)
	m.HandleFunc("GET /api/workspaces/{ws}/audit", h.handleAudit)
	m.HandleFunc("POST /api/invites/{invite}/accept", h.handleAccept)
	m.HandleFunc("POST /api/invites/{invite}/decline", h.handleDecline)
	m.HandleFunc("/api/workspaces/", func(w http.ResponseWriter, r *http.Request) { jsonError(w, http.StatusNotFound, "not found") })
	m.HandleFunc("/api/invites/", func(w http.ResponseWriter, r *http.Request) { jsonError(w, http.StatusNotFound, "not found") })
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// Errors the store returns; each maps to one answer.
var (
	errNotFound    = errors.New("This workspace doesn't exist or you're no longer a member.")
	errForbidden   = errors.New("Only the workspace owner can do that.")
	errPlan        = errors.New("Inviting members and changing roles need the Pro Team plan.")
	errFull        = errors.New("This workspace has reached its member limit.")
	errInvalid     = errors.New("invalid request")
	errExists      = errors.New("That person is already a member.")
	errInviteGone  = errors.New("This invite has expired or was withdrawn.")
	errTooMany     = errors.New("You've reached the limit of workspaces you can own.")
	errTooManyJoin = errors.New("You're already in the maximum number of workspaces.")
	errOwner       = errors.New("The owner's role can't be changed and the owner can't be removed.")
	errConfirm     = errors.New("Type the workspace name exactly to delete it.")
)

func (h *Handler) answer(w http.ResponseWriter, what string, err error) {
	status := 0
	switch err {
	case errNotFound, errInviteGone:
		status = http.StatusNotFound
	case errForbidden, errPlan, errOwner:
		status = http.StatusForbidden
	case errFull, errExists, errTooMany, errTooManyJoin:
		status = http.StatusConflict
	case errInvalid, errConfirm:
		status = http.StatusBadRequest
	}
	if status != 0 {
		jsonError(w, status, err.Error())
		return
	}
	h.cfg.Log.Error(what, "err", err)
	jsonError(w, http.StatusInternalServerError, "something went wrong")
}

// caller authenticates and rate limits.
func (h *Handler) caller(w http.ResponseWriter, r *http.Request, mutation bool) (identity.Identity, bool) {
	id, ok := h.cfg.Auth(w, r, mutation)
	if !ok {
		return id, false
	}
	rl := h.readRL
	if mutation {
		rl = h.writeRL
	}
	if !rl.Allow(id.UserID) {
		w.Header().Set("Retry-After", "60")
		jsonError(w, http.StatusTooManyRequests, "Too many requests. Try again in a minute.")
		return id, false
	}
	return id, true
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// pathID reads a UUID path value. A malformed id is answered like a missing
// one.
func pathID(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	v := r.PathValue(name)
	if !uuidRe.MatchString(v) {
		jsonError(w, http.StatusNotFound, errNotFound.Error())
		return "", false
	}
	return v, true
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		jsonError(w, http.StatusBadRequest, errInvalid.Error())
		return false
	}
	return true
}

func cleanName(s string) (string, bool) {
	s = strings.Join(strings.Fields(s), " ")
	n := utf8.RuneCountInString(s)
	if n == 0 || n > maxNameRunes || !utf8.ValidString(s) {
		return "", false
	}
	return s, true
}

var emailRe = regexp.MustCompile(`^[^@\s]{1,64}@[^@\s]+\.[^@\s]+$`)

func cleanEmail(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	return s, len(s) <= 254 && emailRe.MatchString(s)
}

// ---------- handlers ----------

func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, false)
	if !ok {
		return
	}
	list, err := h.store.List(r.Context(), id, h.now())
	if err != nil {
		h.answer(w, "list workspaces", err)
		return
	}
	plan, err := h.teamPlan(r.Context(), id)
	if err != nil {
		h.answer(w, "team plan", err)
		return
	}
	list.CanCreate = plan != "" && list.Owned < MaxOwned
	writeJSON(w, http.StatusOK, list)
}

// teamPlan is the plan a new workspace of id gets, or "" if id can't
// create one.
func (h *Handler) teamPlan(ctx context.Context, id identity.Identity) (string, error) {
	if h.cfg.TeamPlan != nil {
		return h.cfg.TeamPlan(ctx, id)
	}
	if !h.cfg.TeamAllowed(id) {
		return "", nil
	}
	ok, err := h.canSync(ctx, id)
	if err != nil || !ok {
		return "", err
	}
	return PlanProTeam, nil
}

func (h *Handler) canSync(ctx context.Context, id identity.Identity) (bool, error) {
	if h.cfg.CanSync == nil {
		return true, nil
	}
	return h.cfg.CanSync(ctx, id)
}

func (h *Handler) handleCreate(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	name, ok := cleanName(in.Name)
	if !ok {
		jsonError(w, http.StatusBadRequest, "Give the workspace a name (up to 80 characters).")
		return
	}
	plan, err := h.teamPlan(r.Context(), id)
	if err != nil {
		h.answer(w, "team plan", err)
		return
	}
	if plan == "" {
		jsonError(w, http.StatusForbidden, "Shared workspaces are part of the Pro Team plan.")
		return
	}
	ws, err := h.store.Create(r.Context(), id, name, plan)
	if err != nil {
		h.answer(w, "create workspace", err)
		return
	}
	writeJSON(w, http.StatusCreated, ws)
}

// handleRename changes workspace settings (owner only): the name, who may
// make share links, or both.
func (h *Handler) handleRename(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return
	}
	ws, ok := pathID(w, r, "ws")
	if !ok {
		return
	}
	var in struct {
		Name      *string `json:"name"`
		ShareRole *string `json:"share_role"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Name == nil && in.ShareRole == nil {
		jsonError(w, http.StatusBadRequest, "invalid request")
		return
	}
	out := map[string]string{}
	if in.ShareRole != nil {
		if *in.ShareRole != ShareOwners && *in.ShareRole != ShareEditors {
			jsonError(w, http.StatusBadRequest, "Pick who can share links: owner or editor.")
			return
		}
	}
	var name string
	if in.Name != nil {
		if name, ok = cleanName(*in.Name); !ok {
			jsonError(w, http.StatusBadRequest, "Give the workspace a name (up to 80 characters).")
			return
		}
		if err := h.store.Rename(r.Context(), id, ws, name); err != nil {
			h.answer(w, "rename workspace", err)
			return
		}
		out["name"] = name
	}
	if in.ShareRole != nil {
		if err := h.store.SetShareRole(r.Context(), id, ws, *in.ShareRole); err != nil {
			h.answer(w, "workspace share setting", err)
			return
		}
		out["share_role"] = *in.ShareRole
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return
	}
	ws, ok := pathID(w, r, "ws")
	if !ok {
		return
	}
	var in struct {
		Confirm string `json:"confirm"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := h.store.Delete(r.Context(), id, ws, in.Confirm); err != nil {
		h.answer(w, "delete workspace", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (h *Handler) handleMembers(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, false)
	if !ok {
		return
	}
	ws, ok := pathID(w, r, "ws")
	if !ok {
		return
	}
	out, err := h.store.Members(r.Context(), id, ws, h.now())
	if err != nil {
		h.answer(w, "list members", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) handleInvite(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return
	}
	ws, ok := pathID(w, r, "ws")
	if !ok {
		return
	}
	var in struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if !decode(w, r, &in) {
		return
	}
	email, ok := cleanEmail(in.Email)
	if !ok {
		jsonError(w, http.StatusBadRequest, "Enter a valid email address.")
		return
	}
	if in.Role != RoleEditor && in.Role != RoleViewer {
		jsonError(w, http.StatusBadRequest, "Pick Editor or Viewer.")
		return
	}
	if !h.inviteRL.Allow(id.UserID) {
		w.Header().Set("Retry-After", "3600")
		jsonError(w, http.StatusTooManyRequests, "Too many invites. Try again later.")
		return
	}
	inv, wsName, err := h.store.Invite(r.Context(), id, ws, email, in.Role, h.now())
	if err != nil {
		h.answer(w, "invite member", err)
		return
	}
	h.sendInvite(r.Context(), id.Email, email, wsName, in.Role)
	writeJSON(w, http.StatusCreated, inv)
}

// sendInvite emails the invitee. It is best effort: the invite also shows in
// their Account drawer once they sign in with that address.
func (h *Handler) sendInvite(ctx context.Context, from, to, wsName, role string) {
	if h.cfg.Mail == nil {
		return
	}
	text := from + " invited you to the workspace \"" + wsName + "\" on Shazydoc as " + article(role) + " " + role + ".\n\n" +
		"To accept, sign in at " + h.cfg.PublicURL + " with the Google account for this email address, then open Account.\n\n" +
		"If you don't know the sender, you can ignore this email. The invite expires in 14 days."
	if err := h.cfg.Mail(ctx, to, "You're invited to a Shazydoc workspace", text); err != nil {
		h.cfg.Log.Error("send invite email", "err", err)
	}
}

func article(role string) string {
	if role == RoleEditor {
		return "an"
	}
	return "a"
}

func (h *Handler) handleRevokeInvite(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return
	}
	ws, ok := pathID(w, r, "ws")
	if !ok {
		return
	}
	inv, ok := pathID(w, r, "invite")
	if !ok {
		return
	}
	if err := h.store.RevokeInvite(r.Context(), id, ws, inv); err != nil {
		h.answer(w, "revoke invite", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func (h *Handler) handleChangeRole(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return
	}
	ws, ok := pathID(w, r, "ws")
	if !ok {
		return
	}
	target, ok := pathID(w, r, "user")
	if !ok {
		return
	}
	var in struct {
		Role *string `json:"role"`
		Lens *string `json:"lens"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Role == nil && in.Lens == nil {
		jsonError(w, http.StatusBadRequest, "Nothing to change.")
		return
	}
	if in.Role != nil && *in.Role != RoleEditor && *in.Role != RoleViewer {
		jsonError(w, http.StatusBadRequest, "Pick Editor or Viewer.")
		return
	}
	if in.Lens != nil {
		l := strings.ToLower(strings.TrimSpace(*in.Lens))
		if l != "" && !core.ValidSlug(l) {
			jsonError(w, http.StatusBadRequest, "A lens is a short lowercase name like backend, frontend or marketing.")
			return
		}
		in.Lens = &l
	}
	if err := h.store.ChangeMember(r.Context(), id, ws, target, in.Role, in.Lens); err != nil {
		h.answer(w, "change member", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"changed": true})
}

func (h *Handler) handleRemove(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return
	}
	ws, ok := pathID(w, r, "ws")
	if !ok {
		return
	}
	target, ok := pathID(w, r, "user")
	if !ok {
		return
	}
	if err := h.store.Remove(r.Context(), id, ws, target); err != nil {
		h.answer(w, "remove member", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"removed": true})
}

func (h *Handler) handleAudit(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, false)
	if !ok {
		return
	}
	ws, ok := pathID(w, r, "ws")
	if !ok {
		return
	}
	items, err := h.store.Audit(r.Context(), id, ws)
	if err != nil {
		h.answer(w, "audit log", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": items})
}

func (h *Handler) handleAccept(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return
	}
	inv, ok := pathID(w, r, "invite")
	if !ok {
		return
	}
	ws, err := h.store.Accept(r.Context(), id, inv, h.now())
	if err != nil {
		h.answer(w, "accept invite", err)
		return
	}
	writeJSON(w, http.StatusOK, ws)
}

func (h *Handler) handleDecline(w http.ResponseWriter, r *http.Request) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return
	}
	inv, ok := pathID(w, r, "invite")
	if !ok {
		return
	}
	if err := h.store.Decline(r.Context(), id, inv); err != nil {
		h.answer(w, "decline invite", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"declined": true})
}
