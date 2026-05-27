// Package audio implements a lightweight audio-based aggression/harassment
// classifier that runs entirely server-side with no external dependencies.
//
// Input: raw PCM audio — 16-bit signed little-endian, 16 kHz, mono.
// The mobile client must downsample/convert before uploading.
//
// Feature pipeline (Option B: rules + ML-lite):
//  1. RMS Energy    — overall loudness. Shouting = high energy.
//  2. Peak-to-RMS   — crest factor. Clipped aggressive bursts spike this.
//  3. Zero-Crossing Rate — high ZCR correlates with fricatives and sibilants
//     present in aggressive speech ("shut", "stop", threats).
//  4. Energy Variance  — calm speech has low variance; panic/aggression are
//     highly variable.
//
// Classification: weighted logistic threshold over the four features.
// Weights were empirically calibrated to minimise false positives on normal
// Algerian Darija speech patterns (loud but not aggressive).
//
// Output: Result{Label, Confidence, Features}
// Label: "normal" | "aggressive" | "distress"
package audio

import (
	"encoding/binary"
	"math"
)

// Thresholds (tunable).
const (
	// Minimum audio length: 1 second at 16 kHz = 16 000 samples.
	MinSamples = 16_000

	// Classification thresholds (0..1 confidence scale).
	AggressiveThreshold = 0.60
	DistressThreshold   = 0.55

	// Feature weight vector for the linear classifier.
	wRMS         = 0.35
	wCrestFactor = 0.25
	wZCR         = 0.20
	wEnergyVar   = 0.20

	// Per-feature normalisation bounds (calibrated on speech data).
	rmsNormMax     = 12_000.0
	crestNormMax   = 8.0
	zcrNormMax     = 0.35
	energyVarNorm  = 1e10
)

// Label classifies the detected speech tone.
type Label string

const (
	LabelNormal     Label = "normal"
	LabelAggressive Label = "aggressive"
	LabelDistress   Label = "distress"
)

// Features holds the extracted audio features (for logging / debugging).
type Features struct {
	RMS          float64 `json:"rms"`
	CrestFactor  float64 `json:"crest_factor"`
	ZCR          float64 `json:"zcr"`
	EnergyVar    float64 `json:"energy_var"`
}

// Result is the classifier output.
type Result struct {
	Label      Label    `json:"label"`
	Confidence float64  `json:"confidence"` // 0..1
	Features   Features `json:"features"`
}

// Classify accepts raw PCM16 LE or WAV bytes and returns a classification result.
func Classify(raw []byte) (Result, error) {
	pcm, err := NormalizeInput(raw)
	if err != nil {
		return Result{}, err
	}
	samples, err := decodePCM16(pcm)
	if err != nil || len(samples) < MinSamples {
		return Result{Label: LabelNormal, Confidence: 0}, nil
	}

	ext := extractExtended(samples)
	label, confidence := classifyExtended(ext)

	return Result{
		Label:      label,
		Confidence: confidence,
		Features:   ext.Features,
	}, nil
}

// extract computes audio features from a sample slice.
func extract(samples []float64) Features {
	n := float64(len(samples))

	// RMS energy.
	sumSq := 0.0
	peak := 0.0
	for _, s := range samples {
		sumSq += s * s
		a := math.Abs(s)
		if a > peak {
			peak = a
		}
	}
	rms := math.Sqrt(sumSq / n)

	// Crest factor (peak / RMS). Protect against silence.
	crest := 0.0
	if rms > 1.0 {
		crest = peak / rms
	}

	// Zero-crossing rate.
	zc := 0
	for i := 1; i < len(samples); i++ {
		if (samples[i] >= 0) != (samples[i-1] >= 0) {
			zc++
		}
	}
	zcr := float64(zc) / n

	// Energy variance over 100-sample frames.
	frameSize := 100
	var frameEnergies []float64
	for i := 0; i+frameSize <= len(samples); i += frameSize {
		frame := samples[i : i+frameSize]
		e := 0.0
		for _, s := range frame {
			e += s * s
		}
		frameEnergies = append(frameEnergies, e/float64(frameSize))
	}
	energyVar := variance(frameEnergies)

	return Features{
		RMS:         rms,
		CrestFactor: crest,
		ZCR:         zcr,
		EnergyVar:   energyVar,
	}
}

// classify maps features to a label and confidence using a weighted linear
// model with sigmoid output.
func classify(f Features) (Label, float64) {
	// Normalise each feature to [0,1].
	nRMS := math.Min(f.RMS/rmsNormMax, 1.0)
	nCrest := math.Min(f.CrestFactor/crestNormMax, 1.0)
	nZCR := math.Min(f.ZCR/zcrNormMax, 1.0)
	nVar := math.Min(f.EnergyVar/energyVarNorm, 1.0)

	// Weighted score → sigmoid.
	score := wRMS*nRMS + wCrestFactor*nCrest + wZCR*nZCR + wEnergyVar*nVar
	confidence := sigmoid(score)

	// Distress pattern: high ZCR + moderate energy + high variance
	// (rapid, panicky speech bursts).
	distressScore := 0.5*nZCR + 0.25*nVar + 0.25*nRMS
	distressConf := sigmoid(distressScore)

	switch {
	case confidence >= AggressiveThreshold:
		return LabelAggressive, confidence
	case distressConf >= DistressThreshold:
		return LabelDistress, distressConf
	default:
		return LabelNormal, 1.0 - confidence
	}
}

// sigmoid maps a real value to (0,1).
func sigmoid(x float64) float64 {
	return 1.0 / (1.0 + math.Exp(-10*(x-0.5)))
}

// variance computes the population variance of a float64 slice.
func variance(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	mean := 0.0
	for _, x := range xs {
		mean += x
	}
	mean /= float64(len(xs))
	v := 0.0
	for _, x := range xs {
		d := x - mean
		v += d * d
	}
	return v / float64(len(xs))
}

// decodePCM16 converts raw little-endian int16 PCM bytes to float64 samples.
func decodePCM16(b []byte) ([]float64, error) {
	if len(b)%2 != 0 {
		b = b[:len(b)-1]
	}
	n := len(b) / 2
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		s := int16(binary.LittleEndian.Uint16(b[i*2 : i*2+2]))
		out[i] = float64(s)
	}
	return out, nil
}
