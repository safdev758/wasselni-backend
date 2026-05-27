-- Document retention policy on ML-flagged incidents (audio stored on disk; URL in audio_snippet_url)
COMMENT ON COLUMN safety_incidents.audio_snippet_url IS
  'Admin playback URL when ML retained a WAV clip (aggressive, distress, sexual_harassment). Empty for normal chunks.';
