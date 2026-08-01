package main

import (
	"crypto/md5"
	"encoding/hex"
	"testing"
)

func TestOldLoginFixture(t *testing.T) {
	b, e := oldLoginPacket("TeSt", "secret", 47, 3)
	if e != nil {
		t.Fatal(e)
	}
	if len(b) != 203 || b[0] != 32 || string(b[7:11]) != "test" {
		t.Fatalf("bad packet")
	}
	h := md5.Sum([]byte("secret"))
	if string(b[39:71]) != hex.EncodeToString(h[:]) {
		t.Fatal("password digest mismatch")
	}
}
