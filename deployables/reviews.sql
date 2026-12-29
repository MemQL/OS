-- Optional product reviews. A missing policy never enables public display.
CREATE TABLE IF NOT EXISTS deployables_review_policy (
 account_id text NOT NULL, site_id text NOT NULL, store_id text NOT NULL,
 display boolean NOT NULL DEFAULT false, approver text NOT NULL DEFAULT '',
 PRIMARY KEY(account_id,site_id,store_id)
);
-- Review invitations: whether they go out, on whose authority, how many days
-- after the order, and with which template and sender. One website invites for a
-- store, or each buyer would be asked twice.
ALTER TABLE deployables_review_policy
 ADD COLUMN IF NOT EXISTS invite boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS invite_by text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS invite_delay smallint NOT NULL DEFAULT 14 CHECK(invite_delay BETWEEN 1 AND 56),
 ADD COLUMN IF NOT EXISTS invite_template text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS invite_sender text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS deployables_review_one_inviter ON deployables_review_policy(account_id,store_id) WHERE invite;
CREATE TABLE IF NOT EXISTS deployables_reviews (
 account_id text NOT NULL, site_id text NOT NULL, store_id text NOT NULL,
 review_id text NOT NULL CHECK(review_id ~ '^[A-Za-z0-9_-]{1,128}$'),
 product varchar(160) NOT NULL, author varchar(120) NOT NULL DEFAULT '',
 title varchar(240) NOT NULL DEFAULT '', body varchar(12000) NOT NULL,
 rating smallint CHECK(rating BETWEEN 1 AND 5),
 submitted timestamptz NOT NULL DEFAULT now(),
 revision integer NOT NULL DEFAULT 1 CHECK(revision>0),
 version integer NOT NULL DEFAULT 0 CHECK(version>=0),
 state text NOT NULL DEFAULT 'waiting' CHECK(state IN ('waiting','published','declined','removed')),
 PRIMARY KEY(account_id,site_id,store_id,review_id)
);
CREATE INDEX IF NOT EXISTS deployables_reviews_list ON deployables_reviews(account_id,site_id,store_id,submitted,review_id);
CREATE INDEX IF NOT EXISTS deployables_reviews_product ON deployables_reviews(account_id,site_id,store_id,product,state);
CREATE TABLE IF NOT EXISTS deployables_review_decisions (
 sequence_id bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
 account_id text NOT NULL, site_id text NOT NULL, store_id text NOT NULL, review_id text NOT NULL,
 revision integer NOT NULL, version integer NOT NULL, actor text NOT NULL, action text NOT NULL, reason text NOT NULL,
 at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(account_id,site_id,store_id,review_id,version),
 FOREIGN KEY(account_id,site_id,store_id,review_id) REFERENCES deployables_reviews(account_id,site_id,store_id,review_id)
);

-- An edit must return to moderation. Old approval cannot cover the new text.
CREATE OR REPLACE FUNCTION deployables_review_edit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF (OLD.account_id,OLD.site_id,OLD.store_id,OLD.review_id) IS DISTINCT FROM (NEW.account_id,NEW.site_id,NEW.store_id,NEW.review_id)
 THEN RAISE EXCEPTION 'review scope is immutable'; END IF;
 IF (OLD.product,OLD.author,OLD.title,OLD.body,OLD.rating) IS DISTINCT FROM (NEW.product,NEW.author,NEW.title,NEW.body,NEW.rating)
 THEN NEW.state:='waiting'; NEW.revision:=OLD.revision+1; NEW.version:=OLD.version+1; END IF;
 RETURN NEW;
END;
$$;
CREATE OR REPLACE TRIGGER deployables_review_recheck BEFORE UPDATE ON deployables_reviews FOR EACH ROW EXECUTE FUNCTION deployables_review_edit();

-- Append the display decision in the same statement that changes policy.
CREATE TABLE IF NOT EXISTS deployables_review_policy_changes (
 sequence_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 account_id text NOT NULL, site_id text NOT NULL, store_id text NOT NULL,
 actor text NOT NULL, action text NOT NULL,
 at timestamptz NOT NULL DEFAULT now()
);
-- The person an approver change names. An instance set up before it kept one.
ALTER TABLE deployables_review_policy_changes ADD COLUMN IF NOT EXISTS subject text NOT NULL DEFAULT '';
ALTER TABLE deployables_review_policy_changes DROP CONSTRAINT IF EXISTS deployables_review_policy_changes_action_check;
ALTER TABLE deployables_review_policy_changes ADD CONSTRAINT deployables_review_policy_changes_action_check
 CHECK (action IN ('hideReviews','showReviews','setApprover','startInvitations','stopInvitations'));
CREATE INDEX IF NOT EXISTS deployables_review_policy_history ON deployables_review_policy_changes(account_id,site_id,store_id,sequence_id DESC);

-- A trusted order source can insert one verified request for each paid line.
-- Keep the one-way digests, never the link, order identifier or address.
CREATE TABLE IF NOT EXISTS deployables_review_requests (
 account_id text NOT NULL, site_id text NOT NULL, store_id text NOT NULL,
 product varchar(160) NOT NULL CHECK(length(product)>0),
 line_digest text NOT NULL CHECK(line_digest ~ '^[0-9a-f]{64}$'),
 token_digest text PRIMARY KEY CHECK(token_digest ~ '^[0-9a-f]{64}$'),
 verified boolean NOT NULL DEFAULT false,
 issued_at timestamptz NOT NULL,
 submitted_at timestamptz, review_id text,
 CHECK ((submitted_at IS NULL) = (review_id IS NULL)),
 CHECK (submitted_at IS NULL OR (submitted_at >= issued_at AND submitted_at < issued_at + interval '720 hours')),
 UNIQUE(account_id,site_id,store_id,line_digest),
 UNIQUE(account_id,site_id,store_id,review_id),
 FOREIGN KEY(account_id,site_id,store_id,review_id) REFERENCES deployables_reviews(account_id,site_id,store_id,review_id)
);

-- Private handover state. Only a confirmed provider receipt enables a buyer
-- link. A terminal receipt retains the deduplication key, never the envelope.
-- subscription_digest is of the buyer and the product, also of one bought once.
CREATE TABLE IF NOT EXISTS deployables_review_invitations (
 account_id text NOT NULL, site_id text NOT NULL, store_id text NOT NULL,
 line_digest text NOT NULL CHECK(line_digest ~ '^[0-9a-f]{64}$'),
 subscription_digest text NOT NULL DEFAULT '' CHECK(subscription_digest='' OR subscription_digest ~ '^[0-9a-f]{64}$'),
 state text NOT NULL CHECK(state IN ('pending','failed','sent','skipped','erased')),
 envelope text NOT NULL DEFAULT '' CHECK(envelope='' OR state IN ('pending','failed')),
 issued_at timestamptz NOT NULL, retry_at timestamptz NOT NULL,
 version bigint NOT NULL DEFAULT 1 CHECK(version>0),
 PRIMARY KEY(account_id,site_id,store_id,line_digest)
);
CREATE INDEX IF NOT EXISTS deployables_review_subscription
 ON deployables_review_invitations(account_id,site_id,store_id,subscription_digest,issued_at DESC)
 WHERE subscription_digest<>'';
