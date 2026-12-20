-- Optional, after hosted_queue.sql. Install as a trusted schema owner.
CREATE TABLE IF NOT EXISTS public.hosted_pipeline_subscriptions (
    account_id text NOT NULL,
    package_id text NOT NULL,
    owner_id text NOT NULL,
    generation bigint GENERATED ALWAYS AS IDENTITY,
    mode text NOT NULL CHECK (mode IN ('off','issues','all')),
    email text NOT NULL DEFAULT '' CHECK (email = '' OR email ~ '^[a-f0-9]{64}$'),
    discord text NOT NULL DEFAULT '' CHECK (discord = '' OR discord ~ '^[a-f0-9]{64}$'),
    PRIMARY KEY (account_id,package_id,owner_id),
    CHECK (mode <> 'off' OR (email = '' AND discord = ''))
);

CREATE TABLE IF NOT EXISTS public.hosted_pipeline_notices (
    version bigint PRIMARY KEY,
    account_id text NOT NULL,
    package_id text NOT NULL,
    owner_id text NOT NULL,
    generation bigint NOT NULL,
    attempt bigint NOT NULL CHECK (attempt > 0),
    revision text NOT NULL CHECK (revision ~ '^[a-f0-9]{40}$'),
    state text NOT NULL CHECK (state IN ('succeeded','failed','cancelled','cleanup')),
    steps integer NOT NULL CHECK (steps BETWEEN 1 AND 64),
    completed integer NOT NULL CHECK (completed BETWEEN 0 AND steps),
    occurred_at timestamptz NOT NULL DEFAULT now(),
    seen_at timestamptz,
    email_state text NOT NULL CHECK (email_state IN ('off','pending','sending','accepted','unknown','skipped')),
    discord_state text NOT NULL CHECK (discord_state IN ('off','pending','sending','accepted','unknown','skipped'))
);

CREATE INDEX IF NOT EXISTS hosted_pipeline_inbox
    ON public.hosted_pipeline_notices (account_id, package_id, owner_id, (seen_at IS NULL) DESC, version DESC);
CREATE INDEX IF NOT EXISTS hosted_pipeline_pending
    ON public.hosted_pipeline_notices (version)
    WHERE email_state='pending' OR discord_state='pending';

-- Workers receive no access to subscriptions or inboxes. The queue update
-- and the selected owner's event commit together, without a network request.
CREATE OR REPLACE FUNCTION public.hosted_pipeline_notify() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
    INSERT INTO public.hosted_pipeline_notices
        (version,account_id,package_id,owner_id,generation,attempt,revision,state,
         steps,completed,email_state,discord_state)
    SELECT NEW.version,NEW.account_id,NEW.package_id,NEW.owner_id,generation,
           NEW.attempt,NEW.revision,NEW.state,NEW.steps,NEW.completed,
           CASE WHEN email='' THEN 'off' ELSE 'pending' END,
           CASE WHEN discord='' THEN 'off' ELSE 'pending' END
    FROM public.hosted_pipeline_subscriptions
    WHERE account_id=NEW.account_id AND package_id=NEW.package_id AND owner_id=NEW.owner_id
      AND (mode='all' OR (mode='issues' AND NEW.state IN ('failed','cleanup')));
    RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION public.hosted_pipeline_notify() FROM PUBLIC;
CREATE OR REPLACE TRIGGER hosted_pipeline_notify
    AFTER UPDATE OF state ON public.hosted_pipeline_attempts FOR EACH ROW
    WHEN (NEW.state IS DISTINCT FROM OLD.state AND NEW.state IN ('succeeded','failed','cancelled','cleanup'))
    EXECUTE FUNCTION public.hosted_pipeline_notify();
