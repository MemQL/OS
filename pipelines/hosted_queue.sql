-- Apply explicitly to the instance before enabling the hosted runner.
-- One durable record per attempt. The request contains no commands or logs.
CREATE TABLE IF NOT EXISTS public.hosted_pipeline_attempts (
    deployment_id text NOT NULL CHECK (deployment_id ~ '^v1:deployables:packageDeployment:[A-Za-z0-9_-]{1,128}$'),
    account_id text NOT NULL CHECK (account_id ~ '^v1:accounts:account:[A-Za-z0-9_-]{1,128}$'),
    package_id text NOT NULL CHECK (package_id ~ '^v1:deployables:package:[A-Za-z0-9_-]{1,128}$'),
    owner_id text NOT NULL CHECK (owner_id ~ '^v1:identity:user:[A-Za-z0-9_-]{1,128}$'),
    revision text NOT NULL CHECK (revision ~ '^[a-f0-9]{40}$'),
    image text NOT NULL CHECK (image ~ '^[a-z0-9][a-z0-9.-]*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)+@sha256:[a-f0-9]{64}$'),
    archive text NOT NULL CHECK (archive ~ '^sha256:[a-f0-9]{64}$'),
    steps integer NOT NULL CHECK (steps BETWEEN 1 AND 64),
    attempt bigint NOT NULL CHECK (attempt > 0),
    version bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
    state text NOT NULL CHECK (state IN ('queued','running','cancelling','succeeded','failed','cancelled','cleanup')),
    completed integer NOT NULL CHECK (completed BETWEEN 0 AND steps),
    requested_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (deployment_id,attempt),
    CHECK (state <> 'queued' OR completed = 0),
    CHECK (state <> 'succeeded' OR completed = steps)
);

-- A second deployment of the same package cannot race a live attempt.
-- A worker interruption never expires the claim. Verify cleanup first.
CREATE UNIQUE INDEX IF NOT EXISTS hosted_pipeline_one_active_package
    ON public.hosted_pipeline_attempts (package_id)
    WHERE state IN ('queued','running','cancelling','cleanup');

-- Existing generic failures have no workload evidence. They retain the
-- full rerun option. Only a verified worker report can identify the step.
ALTER TABLE public.hosted_pipeline_attempts
 ADD COLUMN IF NOT EXISTS reused integer NOT NULL DEFAULT 0
   CHECK (reused >= 0 AND reused < steps AND (reused = 0 OR attempt > 1)
     AND (completed >= reused OR (state IN ('queued','cancelled') AND completed = 0))),
 ADD COLUMN IF NOT EXISTS failed_step integer NOT NULL DEFAULT 0
   CHECK (failed_step = 0 OR (state = 'failed' AND failed_step = completed + 1 AND failed_step <= steps));
