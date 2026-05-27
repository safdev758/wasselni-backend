package audio

import "math"

// Harassment detection tuned for in-cab Algerian Darija (and mixed French/Arabic).
//
// Sexual harassment and verbal abuse in ride contexts often show:
//   - sustained raised voice (high RMS, moderate-low crest — not clipped music)
//   - sharp fricatives / sibilants (elevated ZCR in bursts)
//   - high short-term energy variance (aggressive phrasing, not steady celebration)
//   - elevated "sharpness" (high-frequency energy ratio via ZCR + flux)
//
// False-positive guards (common in Darija):
//   - Very high crest alone (phone feedback, horn)
//   - High RMS + low variance (steady loud conversation, AC noise)
//   - Low ZCR + high RMS (muffled / distance speech)

const (
	harassmentThreshold     = 0.58
	sexualHarassmentThreshold = 0.52

	wHarassRMS     = 0.22
	wHarassZCR     = 0.24
	wHarassVar     = 0.22
	wHarassFlux    = 0.18
	wHarassBurst   = 0.14

	celebrationRMSMin = 0.75 // normalised RMS above this
	celebrationVarMax = 0.28 // but low variance → likely not harassment
)

// ExtendedFeatures adds spectral/temporal cues beyond the base feature set.
type ExtendedFeatures struct {
	Features
	SpectralFlux   float64 `json:"spectral_flux"`
	Sharpness      float64 `json:"sharpness"`
	BurstScore     float64 `json:"burst_score"`
	LowBandRatio   float64 `json:"low_band_ratio"`
	HarassmentScore float64 `json:"harassment_score"`
}

// LabelSexualHarassment is emitted when harassment score crosses the sexual-harassment band.
const LabelSexualHarassment Label = "sexual_harassment"

func extractExtended(samples []float64) ExtendedFeatures {
	base := extract(samples)
	flux := spectralFlux(samples)
	sharp := math.Min(base.ZCR/zcrNormMax*0.6+flux*0.4, 1.0)
	burst := burstiness(samples)
	lowBand := lowBandEnergyRatio(samples)

	hScore := wHarassRMS*math.Min(base.RMS/rmsNormMax, 1.0) +
		wHarassZCR*math.Min(base.ZCR/zcrNormMax, 1.0) +
		wHarassVar*math.Min(base.EnergyVar/energyVarNorm, 1.0) +
		wHarassFlux*flux +
		wHarassBurst*burst

	// Darija celebration / loud friendly speech guard
	nRMS := math.Min(base.RMS/rmsNormMax, 1.0)
	nVar := math.Min(base.EnergyVar/energyVarNorm, 1.0)
	if nRMS >= celebrationRMSMin && nVar <= celebrationVarMax && sharp < 0.45 {
		hScore *= 0.55
	}
	if base.CrestFactor > 10 && sharp < 0.35 {
		hScore *= 0.5 // clipping / non-speech
	}

	return ExtendedFeatures{
		Features:        base,
		SpectralFlux:    flux,
		Sharpness:       sharp,
		BurstScore:      burst,
		LowBandRatio:    lowBand,
		HarassmentScore: math.Min(hScore, 1.0),
	}
}

func classifyExtended(ext ExtendedFeatures) (Label, float64) {
	label, conf := classify(ext.Features)

	// Sexual / verbal harassment band: high harassment score + sharp bursts
	if ext.HarassmentScore >= sexualHarassmentThreshold &&
		ext.Sharpness >= 0.38 &&
		ext.BurstScore >= 0.35 &&
		ext.Features.ZCR >= 0.08 {
		return LabelSexualHarassment, ext.HarassmentScore
	}

	if ext.HarassmentScore >= harassmentThreshold && label == LabelAggressive {
		return LabelAggressive, math.Max(conf, ext.HarassmentScore)
	}

	if ext.HarassmentScore >= harassmentThreshold && label == LabelDistress {
		return LabelDistress, math.Max(conf, ext.HarassmentScore*0.9)
	}

	return label, conf
}

// spectralFlux approximates frame-to-frame spectral change using amplitude deltas.
func spectralFlux(samples []float64) float64 {
	frame := 256
	if len(samples) < frame*2 {
		return 0
	}
	var flux float64
	var n int
	prev := frameEnergy(samples[:frame])
	for i := frame; i+frame <= len(samples); i += frame {
		cur := frameEnergy(samples[i : i+frame])
		d := math.Abs(cur - prev)
		flux += d
		n++
		prev = cur
	}
	if n == 0 {
		return 0
	}
	return math.Min(flux/float64(n)/1e8, 1.0)
}

func frameEnergy(frame []float64) float64 {
	e := 0.0
	for _, s := range frame {
		e += s * s
	}
	return e / float64(len(frame))
}

// burstiness: fraction of frames that are loud relative to median (aggressive shouts).
func burstiness(samples []float64) float64 {
	frame := 400
	if len(samples) < frame*3 {
		return 0
	}
	var energies []float64
	for i := 0; i+frame <= len(samples); i += frame {
		energies = append(energies, frameEnergy(samples[i:i+frame]))
	}
	if len(energies) < 3 {
		return 0
	}
	med := median(energies)
	if med <= 0 {
		return 0
	}
	loud := 0
	for _, e := range energies {
		if e > med*2.2 {
			loud++
		}
	}
	return float64(loud) / float64(len(energies))
}

// lowBandEnergyRatio proxies energy in low frequencies via smoothed sample deltas.
func lowBandEnergyRatio(samples []float64) float64 {
	if len(samples) < 64 {
		return 0
	}
	var low, total float64
	for i := 1; i < len(samples); i++ {
		d := math.Abs(samples[i] - samples[i-1])
		total += d
		if i%4 == 0 {
			low += d
		}
	}
	if total <= 0 {
		return 0
	}
	return math.Min(low/total, 1.0)
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	cp := make([]float64, len(xs))
	copy(cp, xs)
	for i := 0; i < len(cp); i++ {
		for j := i + 1; j < len(cp); j++ {
			if cp[j] < cp[i] {
				cp[i], cp[j] = cp[j], cp[i]
			}
		}
	}
	mid := len(cp) / 2
	if len(cp)%2 == 0 {
		return (cp[mid-1] + cp[mid]) / 2
	}
	return cp[mid]
}
