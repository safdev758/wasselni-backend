package audio

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
)

const sampleRate = 16000

// ShouldRetainAudio is true when the chunk should be stored for admin review.
func ShouldRetainAudio(label Label) bool {
	switch label {
	case LabelAggressive, LabelDistress, LabelSexualHarassment:
		return true
	default:
		return false
	}
}

// SaveEvidence writes PCM as WAV under dir/{incidentID}.wav. Returns API path fragment.
func SaveEvidence(dir, incidentID string, pcm []byte) (string, error) {
	if len(pcm) == 0 {
		return "", fmt.Errorf("empty audio")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	wav := PCMToWAV(pcm, sampleRate)
	path := filepath.Join(dir, incidentID+".wav")
	if err := os.WriteFile(path, wav, 0o640); err != nil {
		return "", err
	}
	return "/api/v1/admin/safety/incidents/" + incidentID + "/audio", nil
}

// ReadEvidence loads a stored WAV for admin playback.
func ReadEvidence(dir, incidentID string) ([]byte, error) {
	return os.ReadFile(filepath.Join(dir, incidentID+".wav"))
}

// DeleteEvidence removes a retained WAV (e.g. rider dismissed a false positive).
func DeleteEvidence(dir, evidenceID string) error {
	err := os.Remove(filepath.Join(dir, evidenceID+".wav"))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// PCMToWAV wraps mono PCM16 LE into a minimal WAV container.
func PCMToWAV(pcm []byte, rate int) []byte {
	if len(pcm)%2 != 0 {
		pcm = pcm[:len(pcm)-1]
	}
	numSamples := len(pcm) / 2
	dataSize := uint32(len(pcm))
	fileSize := 36 + dataSize

	hdr := make([]byte, 44)
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], fileSize)
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1)
	binary.LittleEndian.PutUint16(hdr[22:24], 1)
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(hdr[28:32], uint32(rate*2))
	binary.LittleEndian.PutUint16(hdr[32:34], 2)
	binary.LittleEndian.PutUint16(hdr[34:36], 16)
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataSize)

	out := make([]byte, 44+len(pcm))
	copy(out, hdr)
	copy(out[44:], pcm)
	_ = numSamples
	return out
}
