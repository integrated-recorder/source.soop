package iss

import (
	"encoding/binary"
	"testing"
)

func TestParentJSONNULTerminationAndBounds(t *testing.T) {
	b := jsonBody([]byte("{\"list\":[{\"quality\":1}]}\x00"))
	p, _, e := parseParents(b)
	if e != nil || len(p) != 1 {
		t.Fatal("NUL-inclusive server JSON rejected")
	}
	binary.LittleEndian.PutUint32(b, 999999)
	if _, _, e := parseParents(b); e == nil {
		t.Fatal("length overrun accepted")
	}
}

func TestCaptureWireLimit(t *testing.T) {
	for _, tc := range []struct {
		configured int64
		want       int64
	}{
		{0, 64 << 20},
		{128 << 20, 128 << 20},
		{512 << 20, 512 << 20},
		{513 << 20, 64 << 20},
		{-1, 64 << 20},
	} {
		if got := captureWireLimit(tc.configured); got != tc.want {
			t.Fatalf("captureWireLimit(%d)=%d, want %d", tc.configured, got, tc.want)
		}
	}
}
