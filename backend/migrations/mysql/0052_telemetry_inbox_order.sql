-- Replace the due-time index with the actual FIFO access order.
-- The covering retry timestamp makes the oldest pending probe constant-sized.
ALTER TABLE telemetry_inbox
 DROP INDEX idx_telemetry_inbox_pending,
 ADD INDEX idx_telemetry_inbox_pending(status,id,next_retry_at);
