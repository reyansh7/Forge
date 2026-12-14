-- Snapshot of the limits each container started with.
--
-- applications.memory_mb / cpu_millis can change at any time, but a running
-- container keeps the budget it started with, so the application row cannot
-- say what a past sample was measured under. Right-sizing (7.18) compares
-- usage with the cap, so it must only use samples taken under one cap. These
-- columns are written when the container starts, with the defaults already
-- filled in (256 MiB, 500 millicores, 256 pids).
--
-- NULL means unknown: every deployment that started before this migration.
-- Nothing back-fills them, because guessing a past limit would let the
-- recommender mix samples. A recommendation ignores unknown rows.

ALTER TABLE deployments
    ADD COLUMN IF NOT EXISTS memory_mb INTEGER CHECK (memory_mb IS NULL OR memory_mb BETWEEN 64 AND 2048),
    ADD COLUMN IF NOT EXISTS cpu_millis INTEGER CHECK (cpu_millis IS NULL OR cpu_millis BETWEEN 100 AND 2000),
    ADD COLUMN IF NOT EXISTS pids_limit INTEGER CHECK (pids_limit IS NULL OR pids_limit BETWEEN 32 AND 1024);
