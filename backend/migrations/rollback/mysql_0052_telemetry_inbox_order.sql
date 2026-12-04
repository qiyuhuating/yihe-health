-- Stop new workers before restoring the old index order.
ALTER TABLE telemetry_inbox
 DROP INDEX idx_telemetry_inbox_pending,
 ADD INDEX idx_telemetry_inbox_pending(status,next_retry_at,id);
DELETE FROM schema_migrations WHERE name='mysql/0052_telemetry_inbox_order.sql';
