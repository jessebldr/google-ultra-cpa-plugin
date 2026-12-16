package pibridge

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const maxFrameBytes = 32 << 20

var frameMagic = [4]byte{'G', 'U', 'P', '1'}

type wireEnvelope struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Op      string          `json:"op,omitempty"`
	Event   string          `json:"event,omitempty"`
	OK      bool            `json:"ok,omitempty"`
	Error   string          `json:"error,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

func encodeFrame(msg any) ([]byte, error) {
	payload, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	if len(payload) > maxFrameBytes {
		return nil, fmt.Errorf("frame size %d exceeds %d limit", len(payload), maxFrameBytes)
	}
	buf := make([]byte, 8+len(payload))
	copy(buf[:4], frameMagic[:])
	binary.BigEndian.PutUint32(buf[4:8], uint32(len(payload)))
	copy(buf[8:], payload)
	return buf, nil
}

func writeFrame(w io.Writer, msg any) error {
	buf, err := encodeFrame(msg)
	if err != nil {
		return err
	}
	_, err = w.Write(buf)
	return err
}

func readFrame(r io.Reader) (wireEnvelope, error) {
	var hdr [8]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return wireEnvelope{}, err
	}
	if hdr[0] != frameMagic[0] || hdr[1] != frameMagic[1] || hdr[2] != frameMagic[2] || hdr[3] != frameMagic[3] {
		return wireEnvelope{}, errors.New("pi bridge protocol magic mismatch on worker stdout")
	}
	size := binary.BigEndian.Uint32(hdr[4:8])
	if size > maxFrameBytes {
		return wireEnvelope{}, fmt.Errorf("pi bridge frame length %d exceeds cap", size)
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return wireEnvelope{}, err
	}
	var env wireEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return wireEnvelope{}, fmt.Errorf("decode pi bridge JSON frame: %w", err)
	}
	return env, nil
}
