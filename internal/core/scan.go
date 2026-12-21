package core

// Secret and PII scanner (docs/planning/phase-2.md P2.3, docs/architecture/security-baseline.md §2). Pattern and entropy
// rules for API keys, tokens, private keys, connection strings with a
// password, internal or staging URLs, emails and card numbers. Text inside
// `backend-only` role blocks is skipped: those blocks are where internal
// details belong. The rules are mirrored in web/js/scan.js and both run
// against shared/test-vectors/scan.json. Every pattern is RE2-safe and has no
// nested quantifiers, so it is also linear in JavaScript.

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"net"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Finding is one likely secret. Value never leaves the server; Excerpt is a
// masked hint for the reviewer.
type Finding struct {
	Rule        string `json:"rule"`
	Label       string `json:"label"`
	Line        int    `json:"line"`
	Excerpt     string `json:"excerpt"`
	Fingerprint string `json:"fingerprint"`
	value       string
}

type scanRule struct {
	name, label string
	re          *regexp.Regexp
	group       int // capture group holding the value (0 = whole match)
	check       func(v string) bool
}

const maxFindings = 100

var scanRules = []scanRule{
	{name: "private_key", label: "Private key", re: regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----`)},
	{name: "aws_access_key", label: "AWS access key", re: regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{name: "github_token", label: "GitHub token", re: regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36,}|\bgithub_pat_[A-Za-z0-9_]{22,}`)},
	{name: "slack_token", label: "Slack token", re: regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`)},
	{name: "stripe_key", label: "Stripe key", re: regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}`)},
	{name: "google_api_key", label: "Google API key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`)},
	{name: "ai_api_key", label: "AI provider API key", re: regexp.MustCompile(`\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}`)},
	{name: "shazydoc_token", label: "Shazydoc token", re: regexp.MustCompile(`\bshz_[a-z]+_[A-Za-z0-9_-]{43}`)},
	{name: "jwt", label: "JWT", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)},
	{name: "connection_string", label: "Connection string with password", re: regexp.MustCompile(`\b(?:postgres(?:ql)?|mysql|mariadb|mongodb(?:\+srv)?|rediss?|amqps?|mssql|sqlserver)://[^\s:/@]+:[^\s@/]+@[^\s/]+`)},
	{name: "internal_url", label: "Internal or staging URL", re: regexp.MustCompile("\\bhttps?://[^\\s/:?#<>\"'`)\\]]+"), check: internalURL},
	{name: "generic_secret", label: "Secret assignment", re: regexp.MustCompile(`(?i)\b(?:api[_-]?key|secret[_-]?key|client[_-]?secret|access[_-]?token|auth[_-]?token|secret|token|password|passwd|pwd)\b["']?\s*[:=]\s*["']?([A-Za-z0-9_+/=.-]{12,})`), group: 1, check: highEntropy},
	{name: "email", label: "Email address", re: regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}\b`), check: realEmail},
	{name: "card_number", label: "Card number", re: regexp.MustCompile(`\b\d(?:[ -]?\d){12,18}\b`), check: luhn},
}

func internalURL(v string) bool {
	i := strings.Index(v, "://")
	host := strings.ToLower(strings.TrimSuffix(v[i+3:], "."))
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
	}
	if host == "localhost" {
		return true
	}
	for _, suf := range []string{".localhost", ".local", ".internal", ".lan", ".corp", ".intranet", ".home.arpa"} {
		if strings.HasSuffix(host, suf) {
			return true
		}
	}
	for _, label := range strings.Split(host, ".") {
		for _, w := range []string{"staging", "stg", "preprod", "uat", "internal", "intranet"} {
			if label == w || strings.HasPrefix(label, w+"-") || strings.HasSuffix(label, "-"+w) {
				return true
			}
		}
	}
	return false
}

// entropy is Shannon entropy in bits per character.
func entropy(s string) float64 {
	counts := map[rune]int{}
	n := 0
	for _, r := range s {
		counts[r]++
		n++
	}
	h := 0.0
	for _, c := range counts {
		p := float64(c) / float64(n)
		h -= p * math.Log2(p)
	}
	return h
}

func highEntropy(v string) bool {
	hasDigit := strings.ContainsAny(v, "0123456789")
	return entropy(v) >= 3.5 && (hasDigit || strings.ContainsAny(v, "+/_-="))
}

func realEmail(v string) bool {
	d := strings.ToLower(v[strings.LastIndexByte(v, '@')+1:])
	for _, x := range []string{"example.com", "example.org", "example.net"} {
		if d == x || strings.HasSuffix(d, "."+x) {
			return false
		}
	}
	for _, suf := range []string{".example", ".test", ".invalid", ".localhost"} {
		if strings.HasSuffix(d, suf) {
			return false
		}
	}
	return true
}

func luhn(v string) bool {
	var digits []int
	for _, c := range v {
		if c >= '0' && c <= '9' {
			digits = append(digits, int(c-'0'))
		}
	}
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum := 0
	for i := len(digits) - 1; i >= 0; i-- {
		d := digits[i]
		if (len(digits)-1-i)%2 == 1 {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return sum%10 == 0
}

func mask(v string) string {
	n := utf8.RuneCountInString(v)
	r := []rune(v)
	keep := 4
	if n <= 8 {
		keep = 1
	}
	return string(r[:keep]) + "…" + " (" + itoa(n) + " chars)"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// Fingerprint identifies a finding by rule and value without storing the value.
func fingerprint(rule, value string) string {
	sum := sha256.Sum256([]byte(rule + "\x00" + value))
	return hex.EncodeToString(sum[:16])
}

// Scan returns likely secrets and PII in text, in line order.
func Scan(text string) []Finding {
	out := []Finding{}
	var stack []string
	var open *fence
	for i, line := range strings.Split(text, "\n") {
		bare := strings.TrimSuffix(line, "\r")
		if open == nil {
			if name, isOpen, ok := roleMarker(bare); ok {
				if isOpen {
					stack = append(stack, name)
				} else {
					for j := len(stack) - 1; j >= 0; j-- {
						if stack[j] == name {
							stack = stack[:j]
							break
						}
					}
				}
				continue
			}
		}
		if f := fenceOf(bare); f != nil {
			if open == nil {
				if !(f.ch == '`' && strings.Contains(f.rest, "`")) {
					open = f
				}
			} else if f.ch == open.ch && f.n >= open.n && strings.TrimSpace(f.rest) == "" {
				open = nil
			}
		}
		skip := false
		for _, s := range stack {
			if s == "backend" {
				skip = true
			}
		}
		if skip {
			continue
		}
		var spans [][2]int
		for _, rule := range scanRules {
			for _, m := range rule.re.FindAllStringSubmatchIndex(bare, -1) {
				s, e := m[0], m[1]
				vs, ve := m[2*rule.group], m[2*rule.group+1]
				overlap := false
				for _, sp := range spans {
					if s < sp[1] && sp[0] < e {
						overlap = true
						break
					}
				}
				if overlap {
					continue
				}
				v := bare[vs:ve]
				if rule.check != nil && !rule.check(v) {
					continue
				}
				spans = append(spans, [2]int{s, e})
				out = append(out, Finding{Rule: rule.name, Label: rule.label, Line: i + 1, Excerpt: mask(v),
					Fingerprint: fingerprint(rule.name, v), value: v})
				if len(out) >= maxFindings {
					return out
				}
			}
		}
	}
	return out
}
