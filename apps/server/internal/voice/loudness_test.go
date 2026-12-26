package voice

import (
	"encoding/binary"
	"math"
	"testing"
)

func pcm16FromFloats(samples []float32) []byte {
	result := make([]byte, len(samples)*2)
	for index, value := range samples {
		quantized := int(math.Round(float64(value) * 32768))
		if quantized > 32767 {
			quantized = 32767
		}
		if quantized < -32768 {
			quantized = -32768
		}
		binary.LittleEndian.PutUint16(result[index*2:index*2+2], uint16(int16(quantized)))
	}
	return result
}

func TestNormalizeSpeechPCM16TargetsActiveSpeechLevel(t *testing.T) {
	const rate = 24000
	samples := make([]float32, rate/2)
	for index := range samples {
		samples[index] = float32(0.08 * math.Sin(2*math.Pi*220*float64(index)/rate))
	}
	normalized, stats, err := NormalizeSpeechPCM16(pcm16FromFloats(samples), rate)
	if err != nil {
		t.Fatalf("NormalizeSpeechPCM16: %v", err)
	}
	if len(normalized) != len(samples)*2 {
		t.Fatalf("normalized length = %d, want %d", len(normalized), len(samples)*2)
	}
	if math.Abs(stats.OutputRMSDB-SpeechRMSTargetDB) > 0.2 {
		t.Fatalf("output RMS = %.2f dBFS, want %.2f", stats.OutputRMSDB, SpeechRMSTargetDB)
	}
	if stats.OutputPeakDB > SpeechPeakCeilingDB+0.05 {
		t.Fatalf("output peak = %.2f dBFS, want at most %.2f", stats.OutputPeakDB, SpeechPeakCeilingDB)
	}
	if binary.LittleEndian.Uint16(normalized[0:2]) != 0 || binary.LittleEndian.Uint16(normalized[len(normalized)-2:]) != 0 {
		t.Fatal("edge fade did not bring the first and last samples to zero")
	}
}

func TestNormalizeSpeechPCM16CapsPeaksWithoutChangingOverallGain(t *testing.T) {
	const rate = 24000
	samples := make([]float32, rate/2)
	samples[len(samples)/2] = 0.95
	normalized, stats, err := NormalizeSpeechPCM16(pcm16FromFloats(samples), rate)
	if err != nil {
		t.Fatalf("NormalizeSpeechPCM16: %v", err)
	}
	if stats.OutputPeakDB > SpeechPeakCeilingDB+0.05 {
		t.Fatalf("output peak = %.2f dBFS, want at most %.2f", stats.OutputPeakDB, SpeechPeakCeilingDB)
	}
	if stats.OutputRMSDB >= stats.SourceRMSDB {
		t.Fatalf("peaky signal should be attenuated: source RMS %.2f, output RMS %.2f", stats.SourceRMSDB, stats.OutputRMSDB)
	}
	largest := int16(0)
	for offset := 0; offset < len(normalized); offset += 2 {
		value := int16(binary.LittleEndian.Uint16(normalized[offset : offset+2]))
		if value > largest {
			largest = value
		}
	}
	if math.Abs(decibels(float64(largest)/32768)-SpeechPeakCeilingDB) > 0.05 {
		t.Fatalf("peak sample = %d, want ceiling from %.2f dBFS", largest, SpeechPeakCeilingDB)
	}
}

func TestNormalizeSpeechPCM16RejectsBrokenFrames(t *testing.T) {
	if _, _, err := NormalizeSpeechPCM16([]byte{0, 1, 2}, 24000); err == nil {
		t.Fatal("odd PCM byte count should fail")
	}
	empty, stats, err := NormalizeSpeechPCM16(nil, 24000)
	if err != nil || len(empty) != 0 || stats.GainDB != 0 {
		t.Fatalf("empty PCM = %x, stats %+v, err %v", empty, stats, err)
	}
}
