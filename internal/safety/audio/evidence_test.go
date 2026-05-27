package audio

import (
	"os"
	"path/filepath"
	"testing"
)

func TestShouldRetainAudio(t *testing.T) {
	if !ShouldRetainAudio(LabelSexualHarassment) {
		t.Fatal("sexual_harassment should be retained")
	}
	if ShouldRetainAudio(LabelNormal) {
		t.Fatal("normal should not be retained")
	}
}

func TestSaveAndReadEvidence(t *testing.T) {
	dir := t.TempDir()
	pcm := make([]byte, MinSamples*2)
	for i := range pcm {
		if i%2 == 0 {
			pcm[i] = 0x10
		}
	}
	id := "test-incident-uuid"
	url, err := SaveEvidence(dir, id, pcm)
	if err != nil {
		t.Fatal(err)
	}
	if url == "" {
		t.Fatal("expected url")
	}
	wav, err := ReadEvidence(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(wav) < 44 {
		t.Fatalf("wav too short: %d", len(wav))
	}
	if string(wav[0:4]) != "RIFF" {
		t.Fatal("not wav")
	}
	if _, err := os.Stat(filepath.Join(dir, id+".wav")); err != nil {
		t.Fatal(err)
	}
}
