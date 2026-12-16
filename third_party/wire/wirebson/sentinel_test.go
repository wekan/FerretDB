package wirebson

import (
	"bytes"
	"testing"
)

func TestSentinelWireTags(t *testing.T) {
	for tag, want := range map[byte]any{0xff: MinKeyType{}, 0x7f: MaxKeyType{}} {
		raw := []byte{8, 0, 0, 0, tag, 'v', 0, 0}
		d, err := RawDocument(raw).Decode()
		if err != nil {
			t.Fatal(err)
		}
		if v := d.Get("v"); v != want {
			t.Fatalf("got %v", v)
		}
		encoded, err := d.Encode()
		if err != nil || !bytes.Equal(encoded, raw) {
			t.Fatalf("got %x, %v", encoded, err)
		}
	}
}
