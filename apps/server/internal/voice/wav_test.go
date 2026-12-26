package voice

import (
	"encoding/binary"
	"math"
	"testing"
)

func makeTestWAV(sampleRate int, format, channels, bits uint16, samples []int16) []byte {
	dataSize := len(samples) * 2
	buffer := make([]byte, 44+dataSize)
	copy(buffer[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buffer[4:8], uint32(36+dataSize))
	copy(buffer[8:12], "WAVE")
	copy(buffer[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buffer[16:20], 16)
	binary.LittleEndian.PutUint16(buffer[20:22], format)
	binary.LittleEndian.PutUint16(buffer[22:24], channels)
	binary.LittleEndian.PutUint32(buffer[24:28], uint32(sampleRate))
	byteRate := sampleRate * int(channels) * int(bits) / 8
	binary.LittleEndian.PutUint32(buffer[28:32], uint32(byteRate))
	blockAlign := channels * bits / 8
	binary.LittleEndian.PutUint16(buffer[32:34], blockAlign)
	binary.LittleEndian.PutUint16(buffer[34:36], bits)
	copy(buffer[36:40], "data")
	binary.LittleEndian.PutUint32(buffer[40:44], uint32(dataSize))
	for index, sample := range samples {
		binary.LittleEndian.PutUint16(buffer[44+index*2:46+index*2], uint16(sample))
	}
	return buffer
}

func TestDecodePCM16WAVValid(t *testing.T) {
	samples := []int16{0, 16384, -16384, 32767, -32768}
	decoded, err := DecodePCM16WAV(makeTestWAV(16000, 1, 1, 16, samples))
	if err != nil {
		t.Fatalf("DecodePCM16WAV returned an error: %v", err)
	}
	if decoded.SampleRate != 16000 {
		t.Fatalf("SampleRate = %d, want 16000", decoded.SampleRate)
	}
	if len(decoded.Samples) != len(samples) {
		t.Fatalf("len(Samples) = %d, want %d", len(decoded.Samples), len(samples))
	}
	if decoded.Samples[0] != 0 || decoded.Samples[1] != 0.5 || decoded.Samples[2] != -0.5 || decoded.Samples[4] != -1 {
		t.Fatalf("unexpected decoded samples: %v", decoded.Samples)
	}
	if math.Abs(float64(decoded.Samples[3])-32767.0/32768.0) > 1e-7 {
		t.Fatalf("positive peak decoded as %v", decoded.Samples[3])
	}
}

func TestDecodePCM16WAVAcceptedRates(t *testing.T) {
	wav24 := makeTestWAV(24000, 1, 1, 16, []int16{1, 2, 3})
	decoded, err := DecodePCM16WAV(wav24, 16000, 24000)
	if err != nil {
		t.Fatalf("24 kHz audio should be accepted: %v", err)
	}
	if decoded.SampleRate != 24000 || len(decoded.Samples) != 3 {
		t.Fatalf("unexpected 24 kHz result: rate=%d samples=%d", decoded.SampleRate, len(decoded.Samples))
	}

	_, err = DecodePCM16WAV(wav24)
	if err == nil || err.Error() != "仅支持 16000 Hz 单声道 16-bit PCM WAV" {
		t.Fatalf("default sample-rate error = %v", err)
	}
	wav8 := makeTestWAV(8000, 1, 1, 16, []int16{1})
	_, err = DecodePCM16WAV(wav8, 16000, 24000)
	if err == nil || err.Error() != "仅支持 16000 / 24000 Hz 单声道 16-bit PCM WAV" {
		t.Fatalf("accepted-rates error = %v", err)
	}
}

func TestDecodePCM16WAVRejectsInvalidHeaders(t *testing.T) {
	base := makeTestWAV(16000, 1, 1, 16, []int16{1})
	clone := func(source []byte) []byte {
		return append([]byte(nil), source...)
	}
	badRIFF := clone(base)
	copy(badRIFF[0:4], "RIFX")
	badWAVE := clone(base)
	copy(badWAVE[8:12], "WAVX")
	cases := []struct {
		name string
		wav  []byte
	}{
		{name: "nil", wav: nil},
		{name: "shorter than 44 bytes", wav: base[:43]},
		{name: "wrong RIFF magic", wav: badRIFF},
		{name: "wrong WAVE magic", wav: badWAVE},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := DecodePCM16WAV(testCase.wav)
			if err == nil || err.Error() != "不是有效的 WAV 音频" {
				t.Fatalf("error = %v, want invalid WAV message", err)
			}
		})
	}
}

func TestDecodePCM16WAVRejectsUnsupportedAndTruncatedChunks(t *testing.T) {
	base := makeTestWAV(16000, 1, 1, 16, []int16{1, 2})
	clone := func(source []byte) []byte {
		return append([]byte(nil), source...)
	}
	missingFmt := clone(base)
	copy(missingFmt[12:16], "JUNK")
	missingData := clone(base)
	copy(missingData[36:40], "JUNK")
	truncatedFmt := clone(base)
	binary.LittleEndian.PutUint32(truncatedFmt[16:20], 4)
	cases := []struct {
		name string
		wav  []byte
		want string
	}{
		{name: "stereo", wav: makeTestWAV(16000, 1, 2, 16, []int16{1}), want: "仅支持 16000 Hz 单声道 16-bit PCM WAV"},
		{name: "8-bit", wav: makeTestWAV(16000, 1, 1, 8, nil), want: "仅支持 16000 Hz 单声道 16-bit PCM WAV"},
		{name: "float format", wav: makeTestWAV(16000, 3, 1, 32, nil), want: "仅支持 16000 Hz 单声道 16-bit PCM WAV"},
		{name: "missing fmt", wav: missingFmt, want: "仅支持 16000 Hz 单声道 16-bit PCM WAV"},
		{name: "missing data", wav: missingData, want: "仅支持 16000 Hz 单声道 16-bit PCM WAV"},
		{name: "truncated fmt declared size", wav: truncatedFmt, want: "不是有效的 WAV 音频"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := DecodePCM16WAV(testCase.wav)
			if err == nil || err.Error() != testCase.want {
				t.Fatalf("error = %v, want %q", err, testCase.want)
			}
		})
	}
}

func TestDecodePCM16WAVHandlesChunkBoundaries(t *testing.T) {
	base := makeTestWAV(16000, 1, 1, 16, []int16{100, -100})
	clone := func(source []byte) []byte {
		return append([]byte(nil), source...)
	}

	truncatedData := clone(base)
	binary.LittleEndian.PutUint32(truncatedData[40:44], 9999)
	decoded, err := DecodePCM16WAV(truncatedData)
	if err != nil || len(decoded.Samples) != 2 {
		t.Fatalf("oversized data chunk should be clamped: len=%d err=%v", len(decoded.Samples), err)
	}

	oddData := clone(base)
	binary.LittleEndian.PutUint32(oddData[40:44], 3)
	decoded, err = DecodePCM16WAV(oddData)
	if err != nil || len(decoded.Samples) != 1 {
		t.Fatalf("odd data size should ignore the trailing byte: len=%d err=%v", len(decoded.Samples), err)
	}

	fmtChunk := base[12:36]
	dataChunk := base[36:]
	junkChunk := []byte{'J', 'U', 'N', 'K', 3, 0, 0, 0, 'x', 'y', 'z', 0}
	body := append([]byte{}, []byte("WAVE")...)
	body = append(body, junkChunk...)
	body = append(body, fmtChunk...)
	body = append(body, dataChunk...)
	withJunk := make([]byte, 8+len(body))
	copy(withJunk[0:4], "RIFF")
	binary.LittleEndian.PutUint32(withJunk[4:8], uint32(len(body)))
	copy(withJunk[8:], body)
	decoded, err = DecodePCM16WAV(withJunk)
	if err != nil || len(decoded.Samples) != 2 {
		t.Fatalf("odd-sized unknown chunk before fmt should be skipped with padding: len=%d err=%v", len(decoded.Samples), err)
	}
}
