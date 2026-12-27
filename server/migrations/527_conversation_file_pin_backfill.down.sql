-- The backfill copies rows and leaves project_file_pin intact. Rolling back 525
-- drops the copies, so there is nothing to undo here.
SELECT 1;
