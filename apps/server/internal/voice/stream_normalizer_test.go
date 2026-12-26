package voice

import (
	"encoding/binary"
	"math"
	"testing"
)

func streamSine(rate int, seconds, amplitude, frequency float64) []byte {
	samples := make([]float32, int(float64(rate)*seconds))
	for index := range samples {
		samples[index] = float32(amplitude * math.Sin(2*math.Pi*frequency*float64(index)/float64(rate)))
	}
	return pcm16FromFloats(samples)
}

func pcmRMS(pcm []byte) float64 {
	if len(pcm) < 2 {
		return 0
	}
	sum := 0.0
	count := len(pcm) / 2
	for index := 0; index < count; index++ {
		value := float64(int16(binary.LittleEndian.Uint16(pcm[index*2:index*2+2]))) / 32768
		sum += value * value
	}
	return math.Sqrt(sum / float64(count))
}

func TestStreamingNormalizerCalibratesOncePerSession(t *testing.T) {
	const rate = 24000
	normalizer := NewStreamingSpeechNormalizer(rate)
	if first := normalizer.Push(streamSine(rate, 0.25, 0.10, 220)); len(first) != 0 {
		t.Fatalf("audio emitted before calibration window: %d bytes", len(first))
	}
	calibrated := normalizer.Push(streamSine(rate, 0.25, 0.10, 220))
	if len(calibrated) != rate {
		// 0.5 s of mono s16le PCM.
		t.Fatalf("calibration output = %d bytes, want %d", len(calibrated), rate)
	}
	quietLevel := pcmRMS(calibrated)
	if math.Abs(20*math.Log10(quietLevel)-SpeechRMSTargetDB) > 0.3 {
		t.Fatalf("calibrated RMS = %.2f dBFS, want %.2f", 20*math.Log10(quietLevel), SpeechRMSTargetDB)
	}
	louder := normalizer.Push(streamSine(rate, 1.5, 0.20, 220))
	if len(louder) < rate {
		t.Fatalf("louder continuation returned only %d bytes", len(louder))
	}
	louderLevel := pcmRMS(louder[len(louder)-rate:])
	if math.Abs(20*math.Log10(louderLevel)-SpeechRMSTargetDB) > 0.7 {
		t.Fatalf("fixed-gain later RMS = %.2f dBFS, want %.2f", 20*math.Log10(louderLevel), SpeechRMSTargetDB)
	}
}

func TestStreamingNormalizerShortTurnAndCancel(t *testing.T) {
	const rate = 24000
	normalizer := NewStreamingSpeechNormalizer(rate)
	shortTurn := normalizer.Push(streamSine(rate, 0.1, 0.1, 220))
	if len(shortTurn) != 0 {
		t.Fatalf("short turn emitted before finish: %d", len(shortTurn))
	}
	tail := normalizer.FinishTurn()
	if len(tail) != int(0.1*rate)*2 {
		t.Fatalf("short turn finish = %d bytes", len(tail))
	}

	cancelNormalizer := NewStreamingSpeechNormalizer(rate)
	_ = cancelNormalizer.Push(streamSine(rate, 0.2, 0.1, 220))
	cancelNormalizer.CancelTurn()
	if bytes := cancelNormalizer.FinishTurn(); len(bytes) != 0 {
		t.Fatalf("cancelled audio was flushed: %d bytes", len(bytes))
	}
}
