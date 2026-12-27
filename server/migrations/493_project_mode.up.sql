ALTER TABLE project ADD COLUMN mode text NOT NULL DEFAULT 'development'
    CHECK (mode IN ('development', 'research'));
