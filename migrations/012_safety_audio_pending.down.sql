DROP TABLE IF EXISTS safety_audio_pending;
ALTER TABLE safety_incidents DROP CONSTRAINT IF EXISTS safety_incidents_source_check;
ALTER TABLE safety_incidents ADD CONSTRAINT safety_incidents_source_check
    CHECK (source IN ('human', 'ml_audio', 'ml_route'));
