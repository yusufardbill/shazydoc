// Copy-ready prompts for an AI coding agent connected to Shazydoc over MCP.
// The words work in any MCP client (Claude Code, Cursor, Codex). `server` is
// the name the agent knows the Shazydoc MCP server by. Kept in step with the
// "Prompts for AI agents" guide note (guide.js).

export const PROMPTS = [
  {
    id: 'document',
    title: 'Document this project',
    hint: 'Read the repo and write its docs into Shazydoc, using the spec templates.',
    text: (server) => `Use the Shazydoc MCP server ("${server}") to document this project.

1. Read the repository: the README, the main packages or modules, configuration, and how it is built, tested and deployed.
2. Call list_templates, pick the templates that fit (for example spec-recon for what exists today, hla for the architecture, adr for each important decision, api-contract for each public endpoint), and call get_template for each one. Follow its headings.
3. Call list_docs and search first, so you update notes that already exist instead of making duplicates.
4. Write one note per document. With read & write access use create_doc and update_doc. With Propose only access use propose_new_doc and propose_update: nothing changes until I accept it in AI review.

Write only what the code shows. Put guesses and gaps under "Open questions". Never copy secrets, API keys, tokens, passwords or .env values into a note. When you're done, list the notes you wrote or proposed.`,
  },
  {
    id: 'check',
    title: 'Check code against the docs',
    hint: 'Compare the code with the spec notes and report where they differ.',
    text: (server) => `Use the Shazydoc MCP server ("${server}") to check this code against its documentation.

1. Call list_docs and search to find the spec notes for this project (architecture, requirements, API contracts, decisions). Read each with get_doc.
2. Compare them with the code as it is now: endpoints, data model, config, behavior and anything the docs promise.
3. For each difference, call flag_mismatch on that note with a short, specific message: what the note says, what the code does, and the file and line. If you can't call flag_mismatch, propose the corrected text with propose_update; if you have neither, just list the differences for me.
4. Don't change code, and don't edit notes directly.

Report only real differences, not style. When you're done, give me a short list of what you flagged and anything you couldn't check.`,
  },
  {
    id: 'session',
    title: 'Update docs after this session',
    hint: 'At the end of a coding session, propose doc changes for what changed.',
    text: (server) => `We're at the end of this coding session. Use the Shazydoc MCP server ("${server}") to bring the docs up to date with what we changed.

1. Look at what changed in this session (the diff, new files, decisions we made in this chat).
2. Call list_docs and search to find the notes those changes touch. Read each with get_doc.
3. For each note that is now out of date, propose the edit with propose_update (or update_doc if you have read & write access). Keep the note's structure and change only what this session changed.
4. For a decision worth keeping, propose a new note with propose_new_doc (or create_doc) using get_template("adr").

Write a one-line message with each change saying why. Never copy secrets or .env values. When you're done, list the notes you changed or proposed.`,
  },
];

// The server name for a token's scope, as in the config examples.
export const serverName = (scope) => (!scope || scope === 'read' || scope === 'write' || scope === 'propose' ? 'shazydoc' : `shazydoc-${scope}`);
