package editsession

import "testing"

func TestSelectEditMatchesReceiptSites(t *testing.T) {
	src := []byte("0123456789abcdef")
	if s, oe, r := SelectEdit(src, "insert", 0); s != 0 || oe != 0 || string(r) != "x" {
		t.Fatalf("insert site 0 = %d,%d,%q", s, oe, r)
	}
	if s, oe, r := SelectEdit(src, "insert", 15); s != 16 || oe != 16 || string(r) != "x" {
		t.Fatalf("insert site 15 = %d,%d,%q", s, oe, r)
	}
	if s, oe, r := SelectEdit(src, "replace", 4); s != 4 || oe != 5 || string(r) != "x" {
		t.Fatalf("replace site 4 = %d,%d,%q", s, oe, r)
	}
	if s, oe, r := SelectEdit([]byte("xx"), "replace", 0); s != 0 || oe != 1 || string(r) != "y" {
		t.Fatalf("replace of x = %d,%d,%q", s, oe, r)
	}
	if s, oe, r := SelectEdit(src, "delete", 8); s != 8 || oe != 9 || r != nil {
		t.Fatalf("delete site 8 = %d,%d,%q", s, oe, r)
	}
}
