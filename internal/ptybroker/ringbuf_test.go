package ptybroker

import "testing"

func TestRingBufferWrapAround(t *testing.T) {
	rb := NewRingBuffer(10)
	_, _ = rb.Write([]byte("0123456"))
	if got := string(rb.Bytes()); got != "0123456" {
		t.Fatalf("got %q, want 0123456", got)
	}
	_, _ = rb.Write([]byte("789abc"))
	if got := string(rb.Bytes()); got != "3456789abc" {
		t.Fatalf("got %q, want 3456789abc", got)
	}
	_, _ = rb.Write([]byte("0123456789XYZ"))
	if got := string(rb.Bytes()); got != "3456789XYZ" {
		t.Fatalf("got %q, want 3456789XYZ", got)
	}
}

func TestTailCleanLines(t *testing.T) {
	rb := NewRingBuffer(1024)
	_, _ = rb.Write([]byte("\x1b[32mhello\x1b[0m\r\nline2\r\nline3\r\n"))
	got := rb.TailCleanLines(2)
	if got != "line2\nline3" {
		t.Fatalf("got %q, want line2\\nline3", got)
	}
}
