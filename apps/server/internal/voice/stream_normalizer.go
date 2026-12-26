package voice

import (
	"encoding/binary"
	"math"
)

const (
	streamCalibrationMs = 250
	streamGainTauMs     = 600
	streamWindowMs      = 20
)

// StreamingSpeechNormalizer keeps one slowly adapting gain for a persistent
// Breeze session. It calibrates on the first 250ms of active speech, then
// follows later sentences with a ~600ms time constant instead of resetting a
// gain for every chunk or sentence. Peaks above a soft knee are limited.
type StreamingSpeechNormalizer struct {
	sampleRate     int
	calibrated     bool
	gain           float64
	smoothedEnergy float64
	pending        []float32
	pcmCarry       []byte
}

func NewStreamingSpeechNormalizer(sampleRate int) *StreamingSpeechNormalizer {
	if sampleRate <= 0 {
		sampleRate = 24000
	}
	return &StreamingSpeechNormalizer{sampleRate: sampleRate, gain: 1}
}

func (n *StreamingSpeechNormalizer) targetGain(energy float64) float64 {
	if energy <= 0 {
		return 1
	}
	target := math.Pow(10, SpeechRMSTargetDB/20)
	gain := target / math.Sqrt(energy)
	if maxGain := math.Pow(10, SpeechMaxBoostDB/20); gain > maxGain {
		gain = maxGain
	}
	return gain
}

func (n *StreamingSpeechNormalizer) activeEnergy(samples []float32) (float64, bool) {
	if len(samples) == 0 {
		return 0, false
	}
	energy := 0.0
	for _, sample := range samples {
		value := float64(sample)
		energy += value * value
	}
	floor := math.Pow(10, SpeechActivityFloorDB/20)
	if math.Sqrt(energy/float64(len(samples))) < floor {
		return 0, false
	}
	return energy / float64(len(samples)), true
}

func (n *StreamingSpeechNormalizer) render(samples []float32) []byte {
	if len(samples) == 0 {
		return nil
	}
	output := make([]byte, len(samples)*2)
	ceiling := math.Pow(10, SpeechPeakCeilingDB/20)
	knee := ceiling * 0.78
	span := ceiling - knee
	for index, sample := range samples {
		value := float64(sample) * n.gain
		sign := 1.0
		if value < 0 {
			sign = -1
			value = -value
		}
		if value > knee {
			value = knee + span*math.Tanh((value-knee)/span)
		}
		value *= sign
		quantized := int(math.Round(value * 32768))
		if quantized > 32767 {
			quantized = 32767
		}
		if quantized < -32768 {
			quantized = -32768
		}
		binary.LittleEndian.PutUint16(output[index*2:index*2+2], uint16(int16(quantized)))
	}
	return output
}

func (n *StreamingSpeechNormalizer) calibratePending(flush bool) bool {
	window := n.sampleRate * streamWindowMs / 1000
	if window < 1 {
		window = 1
	}
	activeEnergy := 0.0
	activeSamples := 0
	for start := 0; start+window <= len(n.pending); start += window {
		energy, active := n.activeEnergy(n.pending[start : start+window])
		if active {
			activeEnergy += energy * float64(window)
			activeSamples += window
		}
	}
	if activeSamples < n.sampleRate*streamCalibrationMs/1000 && !(flush && activeSamples > 0) {
		return false
	}
	n.smoothedEnergy = activeEnergy / float64(activeSamples)
	n.gain = n.targetGain(n.smoothedEnergy)
	n.calibrated = true
	return true
}

func (n *StreamingSpeechNormalizer) process(flush bool) []byte {
	window := n.sampleRate * streamWindowMs / 1000
	if window < 1 {
		window = 1
	}
	if !n.calibrated && !n.calibratePending(flush) {
		if !flush {
			return nil
		}
		// A whole turn with no active speech should not lock gain for later turns.
		passthrough := n.render(n.pending)
		n.pending = nil
		return passthrough
	}
	alpha := 1 - math.Exp(-float64(streamWindowMs)/float64(streamGainTauMs))
	consumed := 0
	output := make([]byte, 0, len(n.pending)*2)
	for start := 0; start+window <= len(n.pending); start += window {
		frame := n.pending[start : start+window]
		if energy, active := n.activeEnergy(frame); active {
			n.smoothedEnergy += alpha * (energy - n.smoothedEnergy)
			n.gain = n.targetGain(n.smoothedEnergy)
		}
		output = append(output, n.render(frame)...)
		consumed = start + window
	}
	if flush && consumed < len(n.pending) {
		remaining := n.pending[consumed:]
		if energy, active := n.activeEnergy(remaining); active {
			n.smoothedEnergy += alpha * (energy - n.smoothedEnergy)
			n.gain = n.targetGain(n.smoothedEnergy)
		}
		output = append(output, n.render(remaining)...)
		consumed = len(n.pending)
	}
	if consumed > 0 {
		remainingCount := copy(n.pending, n.pending[consumed:])
		n.pending = n.pending[:remainingCount]
	}
	if flush {
		n.pending = nil
		n.pcmCarry = nil
	}
	return output
}

// Push accepts arbitrary PCM chunk boundaries and returns audio ready to stream.
func (n *StreamingSpeechNormalizer) Push(pcm []byte) []byte {
	if len(pcm) == 0 {
		return nil
	}
	data := pcm
	if len(n.pcmCarry) > 0 {
		data = make([]byte, 0, len(n.pcmCarry)+len(pcm))
		data = append(data, n.pcmCarry...)
		data = append(data, pcm...)
		n.pcmCarry = nil
	}
	if len(data)%2 != 0 {
		n.pcmCarry = append(n.pcmCarry, data[len(data)-1])
		data = data[:len(data)-1]
	}
	if len(data) == 0 {
		return nil
	}
	samples := make([]float32, len(data)/2)
	for index := range samples {
		samples[index] = float32(float64(int16(binary.LittleEndian.Uint16(data[index*2:index*2+2]))) / 32768)
	}
	n.pending = append(n.pending, samples...)
	return n.process(false)
}

// FinishTurn flushes a short reply that ended before the calibration window.
func (n *StreamingSpeechNormalizer) FinishTurn() []byte {
	return n.process(true)
}

func (n *StreamingSpeechNormalizer) CancelTurn() {
	n.pending = nil
	n.pcmCarry = nil
}
