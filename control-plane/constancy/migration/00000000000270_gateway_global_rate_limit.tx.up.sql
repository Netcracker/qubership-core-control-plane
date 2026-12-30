ALTER TABLE node_groups ADD COLUMN IF NOT EXISTS global_rate_limit text NOT NULL DEFAULT '';
