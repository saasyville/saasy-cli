package testutil

import (
	"encoding/binary"
	"time"
)

// ZoneBytes is a time zone's file, of one offset from UTC all year.
func ZoneBytes(name string, offset time.Duration) []byte {
	raw := append([]byte("TZif"), make([]byte, 16)...)
	for _, count := range []uint32{0, 0, 0, 0, 1, uint32(len(name) + 1)} {
		raw = binary.BigEndian.AppendUint32(raw, count)
	}
	raw = binary.BigEndian.AppendUint32(raw, uint32(int32(offset/time.Second)))
	raw = append(raw, 0, 0)
	return append(append(raw, name...), 0)
}
