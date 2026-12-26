package voice

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// DecodedWAV holds mono float samples in the range [-1, 1] and their source rate.
type DecodedWAV struct {
	Samples    []float32
	SampleRate int
}

// DecodePCM16WAV decodes a mono 16-bit PCM WAV. When no sample rates are
// supplied, only 16000 Hz is accepted. Chunk bounds are checked before every read.
func DecodePCM16WAV(buffer []byte, acceptedSampleRates ...int) (DecodedWAV, error) {
	rates := acceptedSampleRates
	if len(rates) == 0 {
		rates = []int{16000}
	}
	if len(buffer) < 44 || string(buffer[0:4]) != "RIFF" || string(buffer[8:12]) != "WAVE" {
		return DecodedWAV{}, errors.New("不是有效的 WAV 音频")
	}

	format := uint16(0)
	channels := uint16(0)
	bits := uint16(0)
	sampleRate := uint32(0)
	dataStart := int64(-1)
	dataSize := int64(0)
	total := int64(len(buffer))

chunkLoop:
	for offset := int64(12); offset+8 <= total; {
		id := string(buffer[offset : offset+4])
		size := int64(binary.LittleEndian.Uint32(buffer[offset+4 : offset+8]))
		content := offset + 8
		switch id {
		case "fmt ":
			// A fmt chunk needs at least the 16 bytes read below. Truncated chunks
			// are rejected instead of reading into a following chunk or past EOF.
			if size < 16 || content+16 > total {
				return DecodedWAV{}, errors.New("不是有效的 WAV 音频")
			}
			format = binary.LittleEndian.Uint16(buffer[content : content+2])
			channels = binary.LittleEndian.Uint16(buffer[content+2 : content+4])
			sampleRate = binary.LittleEndian.Uint32(buffer[content+4 : content+8])
			bits = binary.LittleEndian.Uint16(buffer[content+14 : content+16])
		case "data":
			dataStart = content
			dataSize = size
			if remaining := total - content; dataSize > remaining {
				dataSize = remaining
			}
			break chunkLoop
		}
		// RIFF chunks are word-aligned, so an odd-sized chunk has one pad byte.
		offset = content + size + size%2
	}

	rateAccepted := false
	for _, rate := range rates {
		if int64(rate) == int64(sampleRate) {
			rateAccepted = true
			break
		}
	}
	if format != 1 || channels != 1 || bits != 16 || !rateAccepted || dataStart < 0 {
		labels := make([]string, len(rates))
		for i, rate := range rates {
			labels[i] = strconv.Itoa(rate)
		}
		return DecodedWAV{}, fmt.Errorf("仅支持 %s Hz 单声道 16-bit PCM WAV", strings.Join(labels, " / "))
	}

	count := dataSize / 2
	samples := make([]float32, int(count))
	for i := int64(0); i < count; i++ {
		start := dataStart + i*2
		value := int16(binary.LittleEndian.Uint16(buffer[start : start+2]))
		samples[int(i)] = float32(value) / 32768
	}
	return DecodedWAV{Samples: samples, SampleRate: int(sampleRate)}, nil
}
