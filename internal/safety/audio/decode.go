package audio

import (
	"encoding/binary"
	"errors"
)

// NormalizeInput accepts raw PCM16 LE or a WAV container and returns PCM samples.
func NormalizeInput(b []byte) ([]byte, error) {
	if len(b) >= 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WAVE" {
		pcm, err := extractWAVPCM(b)
		if err != nil {
			return nil, err
		}
		return pcm, nil
	}
	return b, nil
}

func extractWAVPCM(wav []byte) ([]byte, error) {
	if len(wav) < 44 {
		return nil, errors.New("wav too short")
	}
	// Walk chunks after fmt
	offset := 12
	for offset+8 <= len(wav) {
		chunkID := string(wav[offset : offset+4])
		chunkSize := int(binary.LittleEndian.Uint32(wav[offset+4 : offset+8]))
		offset += 8
		if offset+chunkSize > len(wav) {
			break
		}
		if chunkID == "data" {
			return wav[offset : offset+chunkSize], nil
		}
		offset += chunkSize
	}
	// Fallback: standard 44-byte header
	if len(wav) > 44 {
		return wav[44:], nil
	}
	return nil, errors.New("wav data chunk not found")
}
