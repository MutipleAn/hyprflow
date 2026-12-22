package protocol

import (
	"encoding/binary"
	"fmt"
	"io"
)

const (
	FrameStdin  byte = 0x01 // Kitty -> PTY raw input bytes
	FrameStdout byte = 0x02 // PTY -> Kitty raw output bytes (zero-parse passthrough)
	FrameResize byte = 0x03 // Kitty -> PTY (uint16 rows, uint16 cols)
	FrameReplay byte = 0x04 // PTY -> Kitty initial ring buffer replay on attach
	FrameRole   byte = 0x05 // PTY -> Kitty role notification ("CONTROL" | "READ_ONLY")
	FrameExit   byte = 0x06 // PTY -> Kitty process exited (int32 exit code)
	FrameError  byte = 0x07 // Server -> Client error text
)

const maxFrameSize = 8 * 1024 * 1024 // 8MB safety limit

type Frame struct {
	Type    byte
	Payload []byte
}

func WriteFrame(w io.Writer, frameType byte, payload []byte) error {
	var hdr [5]byte
	hdr[0] = frameType
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func ReadFrame(r io.Reader) (Frame, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	length := binary.BigEndian.Uint32(hdr[1:5])
	if length > maxFrameSize {
		return Frame{}, fmt.Errorf("ptyframe: payload too large (%d bytes)", length)
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return Frame{}, err
		}
	}
	return Frame{Type: hdr[0], Payload: payload}, nil
}

func EncodeResize(rows, cols uint16) []byte {
	var b [4]byte
	binary.BigEndian.PutUint16(b[0:2], rows)
	binary.BigEndian.PutUint16(b[2:4], cols)
	return b[:]
}

func DecodeResize(payload []byte) (rows, cols uint16, err error) {
	if len(payload) != 4 {
		return 0, 0, fmt.Errorf("ptyframe: invalid resize payload length %d", len(payload))
	}
	return binary.BigEndian.Uint16(payload[0:2]), binary.BigEndian.Uint16(payload[2:4]), nil
}

func EncodeExit(code int) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[0:4], uint32(int32(code)))
	return b[:]
}

func DecodeExit(payload []byte) int {
	if len(payload) != 4 {
		return -1
	}
	return int(int32(binary.BigEndian.Uint32(payload[0:4])))
}
