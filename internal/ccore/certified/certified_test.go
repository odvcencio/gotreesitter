package certified

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func mustPanic(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatalf("%s: did not panic", name)
		}
	}()
	fn()
}

func TestMakeBlobMapPanicsOnDuplicate(t *testing.T) {
	var blob [32]byte
	blob[0] = 1
	mustPanic(t, "makeBlobMap duplicate blob", func() {
		makeBlobMap([]blobEntry{
			{blob: blob, cert: Cert{Modes: Fresh}},
			{blob: blob, cert: Cert{Modes: Incr}},
		})
	})

	// Distinct keys are accepted and all are retained.
	var other [32]byte
	other[0] = 2
	blobs := makeBlobMap([]blobEntry{
		{blob: blob, cert: Cert{Modes: Fresh}},
		{blob: other, cert: Cert{Modes: Incr}},
	})
	if len(blobs) != 2 {
		t.Fatalf("makeBlobMap distinct keys: len = %d, want 2", len(blobs))
	}
	if blobs[blob].Modes != Fresh || blobs[other].Modes != Incr {
		t.Fatalf("makeBlobMap distinct keys: got modes %d/%d, want %d/%d",
			blobs[blob].Modes, blobs[other].Modes, Fresh, Incr)
	}
}

func TestCertHasProvider(t *testing.T) {
	c := Cert{Providers: []string{"table-v1", "other"}}
	if !c.HasProvider("table-v1") || !c.HasProvider("other") {
		t.Fatal("HasProvider missed a listed provider")
	}
	if c.HasProvider("missing") {
		t.Fatal("HasProvider reported an unlisted provider")
	}
	if (Cert{}).HasProvider("table-v1") {
		t.Fatal("empty Cert.HasProvider reported a provider")
	}
}

func TestBlobsMatchCertificatesJSON(t *testing.T) {
	if len(Blobs) == 0 {
		t.Fatal("len(Blobs) = 0, want generated certificates")
	}
	path := filepath.Join("..", "..", "..", "testdata", "ccore_certificates.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var entries []struct {
		BlobSHA256 string `json:"BlobSHA256"`
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	unique := make(map[string]bool, len(entries))
	for _, e := range entries {
		unique[e.BlobSHA256] = true
	}
	if len(unique) != len(Blobs) {
		t.Fatalf("unique BlobSHA256 entries = %d, len(Blobs) = %d", len(unique), len(Blobs))
	}
	for hexKey := range unique {
		raw, err := hex.DecodeString(hexKey)
		if err != nil {
			t.Fatalf("BlobSHA256 %q is not hex: %v", hexKey, err)
		}
		if len(raw) != 32 {
			t.Fatalf("BlobSHA256 %q decodes to %d bytes, want 32", hexKey, len(raw))
		}
		var key [32]byte
		copy(key[:], raw)
		if _, ok := Blobs[key]; !ok {
			t.Fatalf("Blobs has no certificate for BlobSHA256 %s", hexKey)
		}
	}
}
