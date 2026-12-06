package audio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

const (
	WAVHeaderSize = 44
	wavFormatPCM  = 1
)

var (
	ErrInvalidWAV = errors.New("invalid WAV file")
)

type WAVInfo struct {
	FormatTag     uint16
	Channels      uint16
	SampleRate    uint32
	ByteRate      uint32
	BlockAlign    uint16
	BitsPerSample uint16
	DataOffset    int
	DataSize      int
	Duration      time.Duration
}

func (i WAVInfo) IsPCM16() bool {
	return i.FormatTag == wavFormatPCM && i.BitsPerSample == 16
}

func (i WAVInfo) IsDeepSeekCompatible() bool {
	if !i.IsPCM16() || (i.Channels != 1 && i.Channels != 2) || !supportedSampleRate(i.SampleRate) {
		return false
	}
	blockAlign := uint16(uint32(i.Channels) * uint32(i.BitsPerSample) / 8)
	return i.BlockAlign == blockAlign && i.ByteRate == i.SampleRate*uint32(blockAlign)
}

func supportedSampleRate(rate uint32) bool {
	switch rate {
	case 8000, 16000, 22050, 24000, 32000, 44100, 48000:
		return true
	default:
		return false
	}
}

func ParseWAV(data []byte) (WAVInfo, error) {
	var info WAVInfo
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return info, ErrInvalidWAV
	}

	var haveFmt, haveData bool
	off := 12
	for off+8 <= len(data) {
		id := string(data[off : off+4])
		size := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		start := off + 8
		end := start + size
		if size < 0 || end < start {
			return info, fmt.Errorf("%w: chunk size overflow", ErrInvalidWAV)
		}
		if end > len(data) {
			if id != "data" {
				break
			}
			end = len(data)
		}

		switch id {
		case "fmt ":
			if size < 16 || start+16 > len(data) {
				return info, fmt.Errorf("%w: truncated fmt chunk", ErrInvalidWAV)
			}
			info.FormatTag = binary.LittleEndian.Uint16(data[start : start+2])
			info.Channels = binary.LittleEndian.Uint16(data[start+2 : start+4])
			info.SampleRate = binary.LittleEndian.Uint32(data[start+4 : start+8])
			info.ByteRate = binary.LittleEndian.Uint32(data[start+8 : start+12])
			info.BlockAlign = binary.LittleEndian.Uint16(data[start+12 : start+14])
			info.BitsPerSample = binary.LittleEndian.Uint16(data[start+14 : start+16])
			haveFmt = true
		case "data":
			info.DataOffset = start
			info.DataSize = end - start
			haveData = true
		}

		off = end
		if size%2 == 1 {
			off++
		}
	}

	if !haveFmt || !haveData {
		return info, fmt.Errorf("%w: missing fmt or data chunk", ErrInvalidWAV)
	}
	if info.Channels == 0 || info.SampleRate == 0 || info.BitsPerSample == 0 || info.BlockAlign == 0 {
		return info, fmt.Errorf("%w: incomplete fmt chunk", ErrInvalidWAV)
	}
	if info.ByteRate == 0 {
		info.ByteRate = info.SampleRate * uint32(info.Channels) * uint32(info.BitsPerSample) / 8
	}
	if info.ByteRate == 0 {
		return info, fmt.Errorf("%w: zero byte rate", ErrInvalidWAV)
	}
	info.Duration = time.Duration(int64(info.DataSize) * int64(time.Second) / int64(info.ByteRate))
	return info, nil
}

func BuildWAVHeader(dataSize int, sampleRate uint32, channels, bitsPerSample uint16) []byte {
	blockAlign := uint16(uint32(channels) * uint32(bitsPerSample) / 8)
	byteRate := sampleRate * uint32(blockAlign)
	h := make([]byte, WAVHeaderSize)
	copy(h[0:4], "RIFF")
	binary.LittleEndian.PutUint32(h[4:8], uint32(36+dataSize))
	copy(h[8:12], "WAVE")
	copy(h[12:16], "fmt ")
	binary.LittleEndian.PutUint32(h[16:20], 16)
	binary.LittleEndian.PutUint16(h[20:22], wavFormatPCM)
	binary.LittleEndian.PutUint16(h[22:24], channels)
	binary.LittleEndian.PutUint32(h[24:28], sampleRate)
	binary.LittleEndian.PutUint32(h[28:32], byteRate)
	binary.LittleEndian.PutUint16(h[32:34], blockAlign)
	binary.LittleEndian.PutUint16(h[34:36], bitsPerSample)
	copy(h[36:40], "data")
	binary.LittleEndian.PutUint32(h[40:44], uint32(dataSize))
	return h
}

func SplitWAV(data []byte, info WAVInfo, segment time.Duration) ([][]byte, []time.Duration, error) {
	if !info.IsPCM16() {
		return nil, nil, fmt.Errorf("%w: only 16-bit PCM can be split directly", ErrInvalidWAV)
	}
	if info.DataOffset < 0 || info.DataSize < 0 || info.DataOffset+info.DataSize > len(data) {
		return nil, nil, fmt.Errorf("%w: data chunk out of bounds", ErrInvalidWAV)
	}
	if info.BlockAlign == 0 {
		return nil, nil, fmt.Errorf("%w: zero block align", ErrInvalidWAV)
	}

	framesPerSegment := durationToFrames(segment, info.SampleRate)
	if framesPerSegment == 0 {
		return nil, nil, fmt.Errorf("segment duration is too short")
	}
	totalFrames := int64(info.DataSize / int(info.BlockAlign))
	if totalFrames == 0 {
		return nil, nil, fmt.Errorf("%w: no audio frames", ErrInvalidWAV)
	}

	var chunks [][]byte
	var durations []time.Duration
	base := info.DataOffset
	for frame := int64(0); frame < totalFrames; frame += framesPerSegment {
		n := min(framesPerSegment, totalFrames-frame)
		nbytes := int(n) * int(info.BlockAlign)
		chunk := make([]byte, WAVHeaderSize+nbytes)
		copy(chunk[:WAVHeaderSize], BuildWAVHeader(nbytes, info.SampleRate, info.Channels, info.BitsPerSample))
		copy(chunk[WAVHeaderSize:], data[base+int(frame)*int(info.BlockAlign):base+int(frame)*int(info.BlockAlign)+nbytes])
		chunks = append(chunks, chunk)
		durations = append(durations, framesToDuration(n, info.SampleRate))
	}
	return chunks, durations, nil
}

func SplitPCM16(raw []byte, sampleRate uint32, channels uint16, segment time.Duration) ([][]byte, []time.Duration, error) {
	blockAlign := int(channels) * 2
	if blockAlign == 0 {
		return nil, nil, fmt.Errorf("invalid channel count")
	}
	framesPerSegment := durationToFrames(segment, sampleRate)
	if framesPerSegment == 0 {
		return nil, nil, fmt.Errorf("segment duration is too short")
	}
	totalFrames := int64(len(raw) / blockAlign)
	if totalFrames == 0 {
		return nil, nil, fmt.Errorf("empty PCM data")
	}

	var chunks [][]byte
	var durations []time.Duration
	for frame := int64(0); frame < totalFrames; frame += framesPerSegment {
		n := min(framesPerSegment, totalFrames-frame)
		nbytes := int(n) * blockAlign
		chunk := make([]byte, WAVHeaderSize+nbytes)
		copy(chunk[:WAVHeaderSize], BuildWAVHeader(nbytes, sampleRate, channels, 16))
		copy(chunk[WAVHeaderSize:], raw[frame*int64(blockAlign):frame*int64(blockAlign)+int64(nbytes)])
		chunks = append(chunks, chunk)
		durations = append(durations, framesToDuration(n, sampleRate))
	}
	return chunks, durations, nil
}

func durationToFrames(d time.Duration, sampleRate uint32) int64 {
	if d <= 0 || sampleRate == 0 {
		return 0
	}
	return int64(d) * int64(sampleRate) / int64(time.Second)
}

func framesToDuration(frames int64, sampleRate uint32) time.Duration {
	if sampleRate == 0 {
		return 0
	}
	return time.Duration(frames) * time.Second / time.Duration(sampleRate)
}
