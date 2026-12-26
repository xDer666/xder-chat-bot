package voice

import (
	"encoding/binary"
	"errors"
	"math"
)

const (
	// SpeechRMSTargetDB is measured over active speech windows, not the silences
	// between them. One gain is applied to the whole reply so emphasis survives.
	SpeechRMSTargetDB     = -18.0
	SpeechPeakCeilingDB   = -1.0
	SpeechActivityFloorDB = -55.0
	SpeechMaxBoostDB      = 12.0
	speechLevelWindowMs   = 20
	speechFadeMs          = 5
)

// SpeechLevelStats describes the single gain applied by NormalizeSpeechPCM16.
type SpeechLevelStats struct {
	SourceRMSDB  float64
	SourcePeakDB float64
	OutputRMSDB  float64
	OutputPeakDB float64
	GainDB       float64
}

func decibels(amplitude float64) float64 {
	if amplitude <= 0 {
		return -120
	}
	return 20 * math.Log10(amplitude)
}

func speechLevels(samples []float64, sampleRate int) (rmsDB, peakDB float64) {
	window := sampleRate * speechLevelWindowMs / 1000
	if window < 1 {
		window = 1
	}
	floor := math.Pow(10, SpeechActivityFloorDB/20)
	activeEnergy := 0.0
	activeCount := 0
	peak := 0.0
	for start := 0; start < len(samples); start += window {
		end := start + window
		if end > len(samples) {
			end = len(samples)
		}
		energy := 0.0
		for _, sample := range samples[start:end] {
			energy += sample * sample
			absolute := math.Abs(sample)
			if absolute > peak {
				peak = absolute
			}
		}
		if math.Sqrt(energy/float64(end-start)) >= floor {
			activeEnergy += energy
			activeCount += end - start
		}
	}
	if activeCount == 0 {
		return -120, decibels(peak)
	}
	return decibels(math.Sqrt(activeEnergy / float64(activeCount))), decibels(peak)
}

// NormalizeSpeechPCM16 applies one gain to a complete mono s16le reply. It
// targets speech RMS and caps the sample peak with that same gain (no per-word
// compression), then adds short edge fades before returning raw PCM bytes.
func NormalizeSpeechPCM16(pcm []byte, sampleRate int) ([]byte, SpeechLevelStats, error) {
	var stats SpeechLevelStats
	if sampleRate <= 0 {
		sampleRate = 24000
	}
	if len(pcm) == 0 {
		return []byte{}, stats, nil
	}
	if len(pcm)%2 != 0 {
		return nil, stats, errors.New("PCM 数据长度必须是 16 位采样的整数倍")
	}
	count := len(pcm) / 2
	samples := make([]float64, count)
	for index := range samples {
		samples[index] = float64(int16(binary.LittleEndian.Uint16(pcm[index*2:index*2+2]))) / 32768
	}
	stats.SourceRMSDB, stats.SourcePeakDB = speechLevels(samples, sampleRate)
	sourceRMS := math.Pow(10, stats.SourceRMSDB/20)
	sourcePeak := math.Pow(10, stats.SourcePeakDB/20)
	targetRMS := math.Pow(10, SpeechRMSTargetDB/20)
	ceiling := math.Pow(10, SpeechPeakCeilingDB/20)
	gain := 1.0
	if sourceRMS > 0 && stats.SourceRMSDB > SpeechActivityFloorDB {
		gain = targetRMS / sourceRMS
		if maxGain := math.Pow(10, SpeechMaxBoostDB/20); gain > maxGain {
			gain = maxGain
		}
	}
	if sourcePeak > 0 && sourcePeak*gain > ceiling {
		gain = ceiling / sourcePeak
	}
	stats.GainDB = decibels(gain)

	output := make([]float64, count)
	fade := sampleRate * speechFadeMs / 1000
	if fade < 1 {
		fade = 1
	}
	if fade > count/2 {
		fade = count / 2
	}
	for index, sample := range samples {
		value := sample * gain
		if fade > 0 {
			if index < fade {
				value *= float64(index) / float64(fade)
			}
			if index >= count-fade {
				value *= float64(count-1-index) / float64(fade)
			}
		}
		output[index] = value
	}
	stats.OutputRMSDB, stats.OutputPeakDB = speechLevels(output, sampleRate)
	normalized := make([]byte, len(pcm))
	for index, value := range output {
		quantized := int(math.Round(value * 32768))
		if quantized > 32767 {
			quantized = 32767
		}
		if quantized < -32768 {
			quantized = -32768
		}
		binary.LittleEndian.PutUint16(normalized[index*2:index*2+2], uint16(int16(quantized)))
	}
	return normalized, stats, nil
}
