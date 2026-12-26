// Built-in guide notes. They live only in memory: never saved, synced,
// exported in backups or counted in All Notes, and they open read-only.
// They show under the #guide tag and in Ctrl/⌘ K search.
import { makeNote } from './notes.js';
import { PROMPTS } from './prompts.js';

export const GUIDE_TAG = 'guide';

const PAGES = [
  ['start', `# Guide: Start here

Shazydoc is a calm Markdown notes app. Your notes live in this browser first, so it works with no account and no internet.

These guide notes are read-only. Each one covers one part of the app:

1. Writing in Markdown
2. Templates
3. Tags and search
4. Pin, Trash and export
5. Your data: local-first and backups
6. Account and cloud sync
7. Version history
8. Share links
9. Integration: publish to your own site
10. Team workspaces and roles
11. Connect your AI tools (MCP)
12. Role Lens and AI Context Pack
13. Prompts for AI agents

Press **Ctrl/⌘ K** and type "Guide" to jump between them.
`],
  ['writing', `# Guide: Writing in Markdown

Type plain Markdown. Marks like \`#\`, \`**\` and \`*\` hide when the cursor moves away, so the note reads like a finished page.

- **Headings:** \`# Title\`, \`## Section\`
- **Bold and italic:** \`**bold**\`, \`*italic*\`
- **Tasks:** \`- [ ] todo\` and \`- [x] done\`; click the box to tick it
- **Links:** \`[text](https://example.com)\`
- **Links to other notes:** type \`[[\` and pick a note from the list; see the note links guide
- **Images:** paste a screenshot or drop a picture into a note; see the images guide
- **Templates:** start an ADR, PRD, Gherkin feature and more from a template; see the templates guide
- **Code:** \`\`inline\`\` or a fenced block with three backticks
- **Tables:** Markdown pipe tables show as a table
- **Diagrams:** a \`\`\`mermaid block is drawn under its source, and on share pages and in exports
- **Callouts:** start a quote with \`> [!NOTE]\` on its own line, then write the text on the next \`>\` lines. TIP, IMPORTANT, WARNING and CAUTION work too, as on GitHub
- **Diffs:** a \`\`\`diff block colors the lines that start with + and -

Select text to bring up a small toolbar for bold, italic, code, link, tag, heading and task.

## Shortcuts

- **New note:** ⌘ N on Mac, Ctrl Alt N elsewhere
- **Search and actions:** Ctrl/⌘ K
- **Save now:** Ctrl/⌘ S (notes also save by themselves)
- **Hide the sidebar:** Ctrl/⌘ \\
- **Focus mode:** Ctrl/⌘ Shift Enter, Esc to leave
`],
  ['links', `# Guide: Links between notes

Type \`[[\` in a note, then a few letters of another note's title, and pick it from the list with the arrow keys and Enter (or a click). It becomes a link that opens that note when you click it. Next to each title the list shows the note's status and roles, if it has them: a link carries the title, so everyone who reads your note sees it.

- The link points at the note itself, so it keeps working when you rename the note.
- Under a note, **Linked from** lists the notes that link to it.
- Links stay inside a space: personal notes link to personal notes, and a workspace's notes to notes in the same workspace.
- A link to a deleted note shows dashed and opens nothing.
- In the Markdown it looks like \`[Release plan](note:…)\`. On the line you're editing, Ctrl/⌘ click opens it.
- Exports and share links show the link's text without the link, since the other note isn't part of the page.
`],
  ['images', `# Guide: Images

Paste a screenshot (Ctrl/⌘ V) or drag a picture into a note. It shows in the note, and its line looks like \`![Image](img:…)\` when the cursor is on it. Change the text in the brackets to describe the picture. Delete the line to remove it.

- PNG, JPEG, WebP and GIF work. Large pictures are made smaller first (1600 px on the longest side), so they load fast. A small GIF stays animated.
- Pictures are kept in this browser with your notes. With cloud sync on, they upload too and show on your other devices. In a workspace, every member sees them.
- **Storage:** synced images count apart from notes. The Free plan includes 10 MB of images, Pro Individual 500 MB, and a workspace 500 MB. When it's full, new pictures stay on this device until there's room.
- A picture you removed from every note is deleted from the cloud an hour later.
- Share links and HTML or PDF exports show the pictures. A Backup ZIP keeps them; a JSON backup and a .md export keep only the \`img:\` line.
`],
  ['templates', `# Guide: Templates

Start a note from a ready-made layout. Click the template button next to **+** above the note list, or press **Ctrl/⌘ K** and type "Template". Every template is free, on every plan and with no account.

- **Architecture Decision Record (ADR):** one technical decision, the options and what follows
- **Product Requirements (PRD):** problem, goals, users, requirements and metrics
- **Gherkin feature:** behavior as Given, When, Then scenarios
- **High-Level Architecture (HLA):** components, data flow and a diagram
- **RFC:** a proposal for review, with alternatives and rollout
- **Bug report**, **Meeting notes**, **API contract** and **Frontend integration**

At the bottom of the menu, **Spec before code** holds 8 templates for planning a project before anyone writes code, one note per step:

1. **Spec state:** start here. It tracks the current step, links the other notes and holds the next step.
2. **Discovery:** the problem, users, data and the MVP target.
3. **Recon:** what already exists. Skip it when there is nothing.
4. **Business requirements (BRD):** goals and the MVP scope as REQ-01, REQ-02 and so on.
5. **Software requirements (SRD):** how each REQ is built, as SYS IDs.
6. **Implementation plan:** small tasks in waves, each with a command that proves it's done.
7. **Verification report:** each REQ checked on the running build, with the real output.
8. **Handoff:** demo script, how to run it, and what production still needs.

**Starter docs**, also in that menu, creates 4 linked example notes in the space you have open: AGENTS.md, architecture and schema, an API contract, and tasks with a handoff. They describe a made-up project, so replace the text with yours. To see what each role gets, open **Export**, then **AI Context Pack…**, and change the lens. In a workspace they start as verified and AI-safe only when the owner creates them, and connected AI tools can read them then. Delete them any time; they share the tag \`#starter\`.

Ask an AI tool to "spec this project before coding" and it follows the same steps.

The new note opens with its title selected, so you can type over it. Replace the *italic prompts* with your own text. The first lines (\`template: adr\` between \`---\` lines) say which template the note came from; keep them so AI tools know the layout.

AI tools connected over MCP can read the same templates (\`list_templates\` and \`get_template\`), so when you ask one for an ADR or a PRD it writes in the same layout. You don't need the names: tell it what you want to build or decide, and it picks the document that fits and says which one.
`],
  ['tags', `# Guide: Tags and search

Type a tag anywhere in a note, like \`#ideas\`. Use a slash to nest them: \`#work/backend\` shows under \`#work\` in the sidebar.

- A tag starts with a letter and may hold letters, digits, \`_\`, \`-\` and \`/\`.
- Tags are case-insensitive.
- Headings (\`# Title\`), code and hex colors like \`#fff\` are not tags.

Click a tag in the sidebar to see its notes. Click it again to go back to All Notes.

## Search

Press **Ctrl/⌘ K** to search note titles and text, find tags (start with \`#\`) and run actions like export, backup or theme. Press Enter on an empty result to create a note with that title.
`],
  ['organize', `# Guide: Pin, Trash and export

Open the note menu (the three dots at the top right of a note) to:

- **Pin** a note so it stays at the top of All Notes.
- **Move to Trash.** Trashed notes can be restored from Trash. Delete forever or Empty removes them for good.
- **Export** a note as Markdown (.md), HTML (.html) or PDF (print).

The **Export** button at the top has the same formats, plus the AI Context Pack for workspaces.
`],
  ['data', `# Guide: Your data

Shazydoc is local-first. Notes are stored in this browser (IndexedDB), so they work offline and nothing leaves your device unless you turn on sync.

Browser data can be cleared, so back up from the **Local-first** menu at the bottom left:

- **Backup ZIP:** every note as a .md file, the pictures they use, plus a backup file to restore from
- **Backup JSON:** one file with every note
- **Restore:** bring a backup back; a newer copy here is kept, and older versions go to history
- **Import .md:** add Markdown files as new notes

Anyone who uses this browser profile can open these notes.
`],
  ['sync', `# Guide: Account and cloud sync

An account is optional. Open the account button at the top right and sign in with an email link or Google.

**Turn on sync** copies this browser's notes to your account and keeps every device up to date. Before it uploads, it offers to download a backup first.

- The footer shows the sync state: Synced, Syncing, Sync off or a problem.
- If the same note changed in two places, the newest edit wins and the other version goes to the note's history. A message tells you, with a button to see the versions.
- Pinning a note or moving it to Trash never changes its text, even from a device with an old copy.
- A note the server refuses is marked **Not synced**; select the mark in the editor to see why. Signing out asks first when workspace notes have changes that didn't sync, because it removes those notes from this browser.
- Cloud notes are not end-to-end encrypted.

**Plans.** The Free plan syncs up to 50 notes or 1 MB on 1 device, plus 10 MB of images. Pro Individual syncs up to 20,000 notes and 200 MB on up to 3 devices, plus 500 MB of images, with share links and publishing to your own site. If you're in a paid team workspace, you get 3 devices on any plan. Over a limit nothing is lost: synced notes stay readable, editable and deletable, you just can't add more until you upgrade or make room. Notes kept only in this browser have no limit. See the plans from the account menu.
`],
  ['history', `# Guide: Version history

Open the note menu and pick **Version history** to see older versions of a note and restore one. Restoring saves the current text to history first.

History keeps:

- a version while you edit, at most one every 10 minutes, the newest 20 in this browser
- the version that lost a sync conflict, marked "replaced by a newer edit"
- the version an AI edit replaced, marked "before AI edit"
`],
  ['share', `# Guide: Share links

With sync on and a plan that includes sharing, open the note menu and pick **Share link…**. Anyone with the link sees a read-only page of the note.

- Pages are hidden from search engines unless you turn that off.
- The page leaves out the frontmatter and role-only blocks.
- **Stop sharing** ends the link at once. Trashing the note or a plan ending stops it too.

Workspace notes can be shared too, with the workspace's plan: your own plan and personal sync don't matter there. The workspace owner picks **Who can share links** in the workspace's settings: owners only (the default), or owners and editors. Viewers never can.

- Only **verified** notes that aren't limited to some \`roles\` can be shared. When an editor changes the note, its link pauses until the owner verifies it again.
- Each note has one link.
- A link stops when the person who made it leaves the workspace or can no longer share there, when the note goes to Trash, or when the workspace's plan ends.
- The owner sees every link of the workspace in its settings and can stop any of them.
`],
  ['integration', `# Guide: Integration

Write articles in Shazydoc and show them on your own website. Your site reads the published notes while it builds and makes its own pages, so articles have your address, your design and full SEO, and they stay up when Shazydoc is down.

It works with any site that has a build step (Astro, Next.js, Eleventy, Hugo and so on). You need cloud sync and a plan with publishing.

## Connect a site

1. Open the account menu, go to **Sites** and select **Add a site**. Copy the token; it's shown once.
2. Put the token in your site's build settings as \`SHAZYDOC_TOKEN\`. Never put it in a page or in browser code: anyone could read it there.
3. Add the script below to your site and run it before each build.
4. Optional: paste your host's **deploy hook** in the site's settings, so publishing starts a build by itself.

## Publish

Open a note's menu and pick **Publish to site…**. It's there for personal notes and for notes in a workspace you own. Set the address, description, date and cover, then select **Publish**.

- The article is a copy. Later edits, yours or an AI tool's, stay in the note until you select **Publish update**. AI tools can't publish.
- The first \`# Heading\` becomes the title. Frontmatter, role-only blocks, comments and lines with only tags are left out, and links to other notes become plain text.
- From a workspace, only a **verified** note can be published. Put \`status: verified\` between two \`---\` lines at the very top of the note. If an editor changes it later, the published version stays up.
- **Unpublish** takes the article off the site at its next build.
- Moving the note to Trash hides the article until you restore the note. Deleting the note forever deletes the article. Neither starts a build; use **Rebuild site** for that.

## Endpoints

The address starts with \`https://shazydoc.cloud/api/content/v1\`. Send the header \`Authorization: Bearer <your site token>\` with every request. All of them only read.

| Request | Answer |
| --- | --- |
| \`GET /articles\` | \`site\` and \`articles\`, newest first, without the text |
| \`GET /articles/{slug}\` | one article, with \`content_md\` and \`images\` |
| \`GET /images/{id}\` | the picture itself |

An article looks like this:

\`\`\`json
{
  "slug": "my-first-post",
  "title": "My first post",
  "description": "Why I moved my blog.",
  "published_on": "2026-12-26",
  "updated_at": "2026-12-26T09:30:00Z",
  "tags": ["blog"],
  "cover": { "id": "9f2c…", "url": "https://shazydoc.cloud/api/content/v1/images/9f2c…", "mime": "image/webp" },
  "content_md": "Hello **world**.\\n\\n![Editor](img:9f2c…)",
  "images": [{ "id": "9f2c…", "url": "https://shazydoc.cloud/api/content/v1/images/9f2c…", "mime": "image/webp" }]
}
\`\`\`

\`cover\` is \`null\` when there is none. A picture in \`content_md\` is written \`img:<id>\`: download it with the token and put your own address there, as the script does.

| Status | Meaning |
| --- | --- |
| 401 | the token is missing, wrong or was replaced |
| 403 | the plan doesn't include publishing now |
| 404 | nothing is published at that address |
| 429 | too many requests; wait a minute |

Let the build fail on any of these. Your host then keeps the last good version of the site online.

## Script

Save it as \`scripts/articles.mjs\`. It needs Node 18 or newer and no packages. It writes every article to \`src/data/articles.json\` and the pictures to \`public/article-images\`.

\`\`\`js
import { mkdir, writeFile } from 'node:fs/promises';

const API = process.env.SHAZYDOC_API || 'https://shazydoc.cloud/api/content/v1';
const headers = { Authorization: 'Bearer ' + process.env.SHAZYDOC_TOKEN };

async function get(url) {
  const res = await fetch(url, { headers });
  if (!res.ok) throw new Error('Shazydoc answered ' + res.status + ' for ' + url);
  return res;
}

await mkdir('public/article-images', { recursive: true });
await mkdir('src/data', { recursive: true });

const list = await (await get(API + '/articles')).json();
const articles = [];
for (const { slug } of list.articles) {
  const article = await (await get(API + '/articles/' + slug)).json();
  for (const image of article.images) {
    const file = '/article-images/' + image.id + '.' + image.mime.split('/')[1];
    const bytes = await (await get(image.url)).arrayBuffer();
    await writeFile('public' + file, Buffer.from(bytes));
    article.content_md = article.content_md.replaceAll('img:' + image.id, file);
    if (article.cover?.id === image.id) article.cover.url = file;
  }
  articles.push(article);
}
await writeFile('src/data/articles.json', JSON.stringify(articles, null, 2));
console.log('Articles: ' + articles.length);
\`\`\`

In \`package.json\`, npm runs a script named \`prebuild\` before \`build\`:

\`\`\`json
"scripts": {
  "prebuild": "node scripts/articles.mjs",
  "build": "astro build"
}
\`\`\`

Then make a list page and one page per \`slug\` from \`articles.json\`, and turn \`content_md\` into HTML with your site's Markdown library, with raw HTML turned off. Shazydoc notes also use GitHub-style callouts (\`> [!NOTE]\`), task lists, \`diff\` blocks and \`mermaid\` diagrams; without support for them they show as quotes, lists and code.

## Deploy hooks

Shazydoc sends a \`POST\` to the hook when you publish, update or unpublish. It must be a public \`https://\` address.

- **Vercel, Netlify, Cloudflare Pages:** make a deploy hook in the project's settings and paste its address.
- **Dokploy:** in the application's **Deployments** tab, copy the webhook URL. Set **Branch** to the branch the application builds, and keep Autodeploy on. If the site builds with a Dockerfile, also turn on **Clean cache** (the code didn't change, so Docker would otherwise reuse the last build with the old articles) and pass the token as a build argument or build secret.

If the hook fails, the article is still published and the app tells you why. Fix the hook, then select **Rebuild site**.
`],
  ['workspaces', `# Guide: Team workspaces and roles

A workspace is a shared set of notes for a team. Switch between personal notes and workspaces at the top of the sidebar.

- **Owner:** manages members and roles, and verifies notes
- **Editor:** writes and edits notes
- **Viewer:** reads only

Create a workspace or invite people under **Shared workspaces** in the account menu; click a workspace there to manage its members and settings, such as who can share links. Invited people need an account to join. Important changes show in the workspace's **Activity**.

**Copy to workspace…** in the note menu copies a personal note into a workspace; the original stays where it was.
`],
  ['mcp', `# Guide: Connect your AI tools (MCP)

Let your own AI tools read your notes, suggest changes or write them through the personal MCP server. It works on every plan: the Free plan includes 1 personal token and 100 tool calls a day. Account, AI access shows how many you've used today and when the count starts again (00:00 UTC). Once they're used up, your AI app gets an error until then.

**claude.ai and Claude apps.** Turn on sync, then in claude.ai go to Settings, Connectors, **Add custom connector** and enter \`https://shazydoc.cloud/mcp\`. Select Connect, sign in to Shazydoc if asked, pick what it can do with your personal notes and in each workspace, and select Allow. Claude Code works the same way without a token: \`claude mcp add --transport http shazydoc https://shazydoc.cloud/mcp\`, then \`/mcp\` to sign in.

**Other tools, with a token.**

1. Turn on sync.
2. Open the account menu, go to **AI access (MCP)**, and create a token. Pick **read-only**, **propose only** or **read & write**. The token is shown once, with prompts you can paste into your AI tool.
3. Add the server to a client that supports remote MCP with a header, for example Claude Code:

\`\`\`
claude mcp add --transport http shazydoc https://shazydoc.cloud/mcp --header "Authorization: Bearer <your token>"
\`\`\`

- **Read-only** tools list, read and search your synced personal notes.
- **Propose only** can also suggest a new note, an edit, or report that a note looks out of date. Suggestions wait under **AI review** in the sidebar, with a count that updates live; nothing changes until you accept one there. Good for agents that run on their own.
- **Read & write** can also create a note and replace a note's text. The old text goes to version history. No tool deletes, trashes or changes settings.
- Notes an AI tool creates count toward your plan's sync limit.
- Connected apps show in the same place and count as your token; **Disconnect** removes one. Tokens expire, and you can rotate or revoke them there.

**Workspaces.** An app you connect by signing in can use your workspaces too. In the account menu, under **AI access (MCP)**, select **Manage access** next to the app and pick a level for each one:

- **Off:** the app can't open it. New workspaces start like this. The app only learns how many are off, not their names.
- **Read only:** it can list, read and search the notes there.
- **Propose only:** it can also suggest a new note or an edit, or report a mismatch. An owner or editor accepts or rejects it in that workspace's **AI review**. An app never changes a workspace note itself.

You can change this at any time, and different apps can have different levels. As a viewer you can give read only, and the app sees just the verified, AI-safe notes for your lens. If the app doesn't notice a change, reconnect it. Then ask for the workspace by name, for example "suggest a new article in my Articles workspace". Creating, renaming and deleting a workspace, and publishing to a site, stay in Shazydoc.

Pasted tokens work as before: one for personal notes, or one for a single workspace; see the Role Lens guide.
`],
  ['lens', `# Guide: Role Lens and AI Context Pack

Workspaces can show each role only the notes meant for it.

**Role Lens.** A note's frontmatter sets its \`status\` (draft, needs_review, verified, deprecated), the \`roles\` that see it and whether it is \`ai_safe\`. Blocks between \`<!-- role:backend-only -->\` and \`<!-- /role:backend-only -->\` show only to that lens. The owner sets each member's lens, and only the owner can mark a note verified. When an editor changes a verified note (or accepts an AI proposal for it), it goes back to needs_review until the owner verifies it again, and the verified version stays in its history.

Put each marker on its own line, with one role name. The editor draws a bar beside every block and shows a hint when a marker looks wrong. When in doubt, text is hidden: a block you forget to close hides the rest of the note, and an opening marker counts inside a code block too. To write about a marker, put it in \`inline code\`.

**AI Context Pack.** Export, then **AI Context Pack…**, builds one Markdown file for a lens, ready to paste into an AI chat. It warns you if it finds something that looks like a secret.

**Workspace AI tokens.** For tools that take a pasted token. (An app that signs in uses **Manage access** instead; see the MCP guide.) A Read & Feedback token reads verified, AI-safe notes for your lens and can report a mismatch. A Developer token can also propose an update. Proposals and reports wait in the workspace's **AI review queue**: owners and editors see **AI review** in the sidebar while the workspace is open, with a count that updates live. Select it to list them where your notes usually are; select one to see its changes and accept or reject it there. The AI never writes a workspace note directly.
`],
  ['prompts', `# Guide: Prompts for AI agents

Paste one of these into Claude Code, Cursor, Codex or any MCP client connected to Shazydoc (see the MCP guide). They assume the server is named "shazydoc". Account, **AI access (MCP)** has a Copy button for each.

${PROMPTS.map((p) => `## ${p.title}\n\n${p.hint}\n\n\`\`\`text\n${p.text('shazydoc')}\n\`\`\``).join('\n\n')}
`],
];

// Fixed ids and dates so the notes look the same on every load.
export function guideNotes() {
  const date = new Date('2026-12-27T00:00:00Z');
  return PAGES.map(([slug, content], i) => ({
    ...makeNote(`${content}\n#${GUIDE_TAG}\n`, date, `guide-${slug}`),
    builtin: true,
    order: i,
  }));
}
