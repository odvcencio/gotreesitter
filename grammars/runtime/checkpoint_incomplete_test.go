package grammarruntime

import (
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

func TestScannerCheckpointIncomplete(t *testing.T) {
	buf := make([]byte, 1024)

	cases := []struct {
		name       string
		scanner    gotreesitter.ExternalScanner
		normal     func(any)
		overflow   func(any)
		wantLength int
	}{
		{
			name:    "agda",
			scanner: agdaExternalScanner{},
			normal: func(p any) {
				s := p.(*agdaState)
				s.indents = []uint16{0, 2, 4}
				s.queuedDedentCount = 1
			},
			overflow: func(p any) {
				s := p.(*agdaState)
				s.indents = make([]uint16, 513)
			},
			wantLength: 0,
		},
		{
			name:    "agda with a second token",
			scanner: agdaExternalScanner{},
			normal:  func(p any) { p.(*agdaState).tokens = nil },
			overflow: func(p any) {
				p.(*agdaState).tokens = []uint16{agdaTokNewline}
			},
			wantLength: 3,
		},
		{
			name:    "bash",
			scanner: bashExternalScanner{},
			normal: func(p any) {
				s := p.(*bshState)
				s.heredocs = []bshHeredoc{{delimiter: []byte("EOF")}}
			},
			overflow: func(p any) {
				s := p.(*bshState)
				s.heredocs = []bshHeredoc{{delimiter: make([]byte, 1013)}}
			},
			wantLength: 0,
		},
		{
			name:    "caddy",
			scanner: caddyExternalScanner{},
			normal: func(p any) {
				s := p.(*caddyScannerState)
				s.indents = []uint16{0, 2, 4}
			},
			overflow: func(p any) {
				s := p.(*caddyScannerState)
				s.indents = make([]uint16, 1026)
			},
			wantLength: 1024,
		},
		{
			name:    "elm",
			scanner: elmExternalScanner{},
			normal: func(p any) {
				s := p.(*elmState)
				s.indents = []uint8{0, 2, 4}
				s.runback = []uint8{0}
			},
			overflow: func(p any) {
				s := p.(*elmState)
				s.indents = make([]uint8, 1022)
			},
			wantLength: 0,
		},
		{
			name:    "firrtl",
			scanner: firrtlExternalScanner{},
			normal: func(p any) {
				s := p.(*firrtlState)
				s.indents = []uint16{0, 2, 4}
			},
			overflow: func(p any) {
				s := p.(*firrtlState)
				s.indents = make([]uint16, 1026)
			},
			wantLength: 1024,
		},
		{
			name:    "fsharp",
			scanner: fsharpExternalScanner{},
			normal: func(p any) {
				s := p.(*fsState)
				s.indents = []uint16{0, 2}
				s.parenIndents = []bool{false, false}
			},
			overflow: func(p any) {
				s := p.(*fsState)
				s.preprocessorIndents = make([]uint16, 256)
			},
			wantLength: 258,
		},
		{
			name:    "hack",
			scanner: hackExternalScanner{},
			normal: func(p any) {
				s := p.(*hackState)
				s.delimiter = []byte("END")
			},
			overflow: func(p any) {
				s := p.(*hackState)
				s.delimiter = make([]byte, 1022)
			},
			wantLength: 0,
		},
		{
			name:    "hcl",
			scanner: hclExternalScanner{},
			normal: func(p any) {
				s := p.(*hclState)
				s.contextStack = []hclContext{{ctxType: 1, heredocIdentifier: "EOF"}}
			},
			overflow: func(p any) {
				s := p.(*hclState)
				s.contextStack = []hclContext{{ctxType: 1, heredocIdentifier: strings.Repeat("a", hclCharMax+1)}}
			},
			wantLength: 0,
		},
		{
			name:    "ocaml",
			scanner: ocamlExternalScanner{},
			normal: func(p any) {
				s := p.(*ocamlScannerState)
				s.inString = true
				s.idLen = 3
				s.id = []int32{'a', 'b', 'c'}
			},
			overflow: func(p any) {
				s := p.(*ocamlScannerState)
				s.inString = true
				s.idLen = ocamlSerializationBufferSize
			},
			wantLength: 1,
		},
		{
			name:    "org",
			scanner: orgExternalScanner{},
			normal: func(p any) {
				s := p.(*orgState)
				s.indents = []int16{-1, 2}
				s.bullets = []int16{orgBulletNone}
				s.sections = []int16{0}
			},
			overflow: func(p any) {
				s := p.(*orgState)
				s.indents = make([]int16, 1026)
			},
			wantLength: 1024,
		},
		{
			name:    "php",
			scanner: phpExternalScanner{},
			normal: func(p any) {
				s := p.(*phpState)
				s.heredocs = []phpHeredoc{{word: []rune("EOF")}}
			},
			overflow: func(p any) {
				s := p.(*phpState)
				s.heredocs = []phpHeredoc{{word: make([]rune, 255)}}
			},
			wantLength: 0,
		},
		{
			name:    "pug",
			scanner: pugExternalScanner{},
			normal: func(p any) {
				s := p.(*pugState)
				s.indents = []uint16{0, 2, 4}
			},
			overflow: func(p any) {
				s := p.(*pugState)
				s.indents = make([]uint16, 1026)
			},
			wantLength: 1024,
		},
		{
			name:    "r",
			scanner: rExternalScanner{},
			normal: func(p any) {
				s := p.(*rScannerState)
				s.stack = []byte{1, 2}
			},
			overflow: func(p any) {
				s := p.(*rScannerState)
				s.stack = make([]byte, rMaxStackSize+1)
			},
			wantLength: 0,
		},
		{
			name:    "ruby",
			scanner: rubyExternalScanner{},
			normal: func(p any) {
				s := p.(*rbyScannerState)
				s.openHeredocs = []rbyHeredoc{{word: []byte("EOF")}}
			},
			overflow: func(p any) {
				s := p.(*rbyScannerState)
				s.openHeredocs = []rbyHeredoc{{word: make([]byte, rbyMaxSerialize)}}
			},
			wantLength: 0,
		},
		{
			name:    "sql",
			scanner: sqlExternalScanner{},
			normal: func(p any) {
				s := p.(*sqlScannerState)
				s.started = true
				s.tag = "tag"
			},
			overflow: func(p any) {
				s := p.(*sqlScannerState)
				s.started = true
				s.tag = strings.Repeat("a", sqlSerializationBufferSize-1)
			},
			wantLength: 0,
		},
		{
			name:    "xml",
			scanner: xMLExternalScanner{},
			normal: func(p any) {
				s := p.(*xmlScannerState)
				s.tags = [][]byte{[]byte("root"), []byte("child")}
			},
			overflow: func(p any) {
				s := p.(*xmlScannerState)
				s.tags = [][]byte{make([]byte, 256)}
			},
			wantLength: 264,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := tc.scanner.Create()
			defer tc.scanner.Destroy(payload)

			status, ok := payload.(scanmode.CheckpointStatus)
			if !ok {
				t.Fatalf("%s payload %T does not implement scanmode.CheckpointStatus", tc.name, payload)
			}

			tc.normal(payload)
			if n := tc.scanner.Serialize(payload, buf); n < 0 {
				t.Fatalf("normal Serialize returned %d", n)
			}
			if status.CheckpointIncomplete() {
				t.Fatalf("normal Serialize set CheckpointIncomplete() = true")
			}

			tc.scanner.Deserialize(payload, nil)
			tc.overflow(payload)
			if got := tc.scanner.Serialize(payload, buf); got != tc.wantLength {
				t.Fatalf("overflow Serialize length = %d, want %d", got, tc.wantLength)
			}
			if !status.CheckpointIncomplete() {
				t.Fatalf("overflow Serialize did not set CheckpointIncomplete() = true")
			}

			// Deserialize must clear the flag.
			tc.scanner.Deserialize(payload, nil)
			if status.CheckpointIncomplete() {
				t.Fatalf("Deserialize(nil) did not clear CheckpointIncomplete()")
			}

			// Re-set overflow and confirm a subsequent normal Serialize clears it too.
			tc.overflow(payload)
			_ = tc.scanner.Serialize(payload, buf)
			if !status.CheckpointIncomplete() {
				t.Fatalf("second overflow Serialize did not set CheckpointIncomplete() = true")
			}
			tc.scanner.Deserialize(payload, nil)
			tc.normal(payload)
			_ = tc.scanner.Serialize(payload, buf)
			if status.CheckpointIncomplete() {
				t.Fatalf("subsequent normal Serialize did not clear CheckpointIncomplete()")
			}
		})
	}
}
