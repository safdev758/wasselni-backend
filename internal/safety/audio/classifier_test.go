package audio

import (
	"testing"
)

func TestClassifyNormalSilence(t *testing.T) {
	pcm := make([]byte, MinSamples*2)
	res, err := Classify(pcm)
	if err != nil {
		t.Fatal(err)
	}
	if res.Label != LabelNormal {
		t.Fatalf("expected normal, got %s", res.Label)
	}
}

func TestClassifySexualHarassmentBand(t *testing.T) {
	samples := make([]float64, MinSamples*2)
	for i := range samples {
		// Sharp bursts + high energy (synthetic aggressive pattern)
		if i%80 < 20 {
			samples[i] = 12000 * float64((i%7)-3)
		} else {
			samples[i] = 2000 * float64((i%5)-2)
		}
	}
	ext := extractExtended(samples)
	if ext.HarassmentScore < 0.3 {
		t.Fatalf("expected elevated harassment score, got %f", ext.HarassmentScore)
	}
}
