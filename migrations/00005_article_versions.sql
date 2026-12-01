-- +goose Up
CREATE TABLE articles (
    id uuid PRIMARY KEY,
    author_id uuid NOT NULL REFERENCES users(id),
    slug text UNIQUE CHECK (slug IS NULL OR slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$'),
    draft_version_id uuid,
    published_version_id uuid,
    is_published boolean NOT NULL DEFAULT false,
    revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0),
    first_published_at timestamptz,
    last_published_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((slug IS NULL AND first_published_at IS NULL) OR (slug IS NOT NULL AND first_published_at IS NOT NULL)),
    CHECK (NOT is_published OR (slug IS NOT NULL AND published_version_id IS NOT NULL)),
    CHECK (draft_version_id IS NULL OR published_version_id IS NULL OR draft_version_id <> published_version_id)
);
CREATE TABLE article_versions (
    id uuid PRIMARY KEY,
    article_id uuid NOT NULL REFERENCES articles(id),
    title text,
    summary text,
    draft_slug text,
    category text,
    body_markdown text,
    cover_url text,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (article_id, id)
);
ALTER TABLE articles ADD CONSTRAINT articles_draft_belongs_to_article
    FOREIGN KEY (id,draft_version_id) REFERENCES article_versions(article_id,id) DEFERRABLE INITIALLY DEFERRED;
ALTER TABLE articles ADD CONSTRAINT articles_published_belongs_to_article
    FOREIGN KEY (id,published_version_id) REFERENCES article_versions(article_id,id) DEFERRABLE INITIALLY DEFERRED;
CREATE TABLE article_version_tags (
    version_id uuid NOT NULL REFERENCES article_versions(id),
    tag text NOT NULL CHECK (btrim(tag) <> ''),
    PRIMARY KEY(version_id,tag)
);
CREATE INDEX articles_public_order_idx ON articles (first_published_at DESC,id DESC) WHERE is_published;
-- +goose StatementBegin
CREATE FUNCTION preserve_article_slug() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.slug IS NOT NULL AND NEW.slug IS DISTINCT FROM OLD.slug THEN
        RAISE EXCEPTION 'published slug is immutable' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER articles_preserve_slug BEFORE UPDATE OF slug ON articles FOR EACH ROW EXECUTE FUNCTION preserve_article_slug();
