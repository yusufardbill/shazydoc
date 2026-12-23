-- The Gemini app registers six redirect URIs (three Google hosts, two paths
-- each); the limit was five.
ALTER TABLE oauth_clients DROP CONSTRAINT oauth_clients_redirect_uris_check;
ALTER TABLE oauth_clients
    ADD CONSTRAINT oauth_clients_redirect_uris_check CHECK (cardinality(redirect_uris) BETWEEN 1 AND 10);
