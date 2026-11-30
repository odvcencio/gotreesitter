package grammars

import (
	"reflect"
	"testing"
)

func TestLocalExportItems(t *testing.T) {
	type item struct {
		text, local, exported string
		typeOnly              bool
	}
	tests := []struct {
		file, source string
		want         []item
	}{
		{"a.js", "export { π, π as default,\r\n /* alias */ π as \"public-name\" }", []item{
			{"π", "π", "π", false}, {"π as default", "π", "default", false},
			{"π as \"public-name\"", "π", "\"public-name\"", false},
		}},
		{"a.ts", "export { type T as U, V }", []item{
			{"type T as U", "T", "U", true}, {"V", "V", "V", false},
		}},
		{"a.js", "export { type as value }", []item{{"type as value", "type", "value", false}}},
		{"a.tsx", "export /* comment */ type { T, U as V }", []item{
			{"T", "T", "T", true}, {"U as V", "U", "V", true},
		}},
		{"a.js", "export { x as y } from 'm'", nil},
		{"a.ts", "export type { T } from 'm'", nil},
		{"a.ts", "export type T = string", nil},
		{"a.js", "export default x", nil},
		{"a.js", "export const x = 1", nil},
		{"a.js", "export {}", nil},
		{"a.ts", "import { x } from 'm'", nil},
	}
	for _, tc := range tests {
		t.Run(tc.source, func(t *testing.T) {
			tree, err := ParseFile(tc.file, []byte(tc.source))
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Release()
			root := tree.RootNode()
			if root.HasError() {
				t.Fatalf("unexpected parse error: %s", root.SExpr(tree.Language()))
			}
			var got []item
			var end uint32
			for _, v := range LocalExportItems(root.NamedChild(0), tree.Language()) {
				if v.Range.StartByte < end || v.LocalRange.StartByte < v.Range.StartByte ||
					v.LocalRange.EndByte > v.Range.EndByte || v.ExportedRange.StartByte < v.Range.StartByte ||
					v.ExportedRange.EndByte > v.Range.EndByte {
					t.Fatalf("invalid source ranges: %+v", v)
				}
				got = append(got, item{tc.source[v.Range.StartByte:v.Range.EndByte],
					tc.source[v.LocalRange.StartByte:v.LocalRange.EndByte],
					tc.source[v.ExportedRange.StartByte:v.ExportedRange.EndByte], v.TypeOnly})
				end = v.Range.EndByte
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

// The pinned TypeScript grammar recovers "type as value" as an erroneous
// specifier. If the grammar learns this spelling, it names a value export.
func TestLocalExportItemsRecovery(t *testing.T) {
	const src = "export { ok, type as value, end }"
	tree, err := ParseFile("a.ts", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	root := tree.RootNode()
	want := []string{"ok", "type", "end"}
	if root.HasError() {
		want = []string{"ok", "end"}
	}
	var names []string
	for _, item := range LocalExportItems(root.NamedChild(0), tree.Language()) {
		if item.TypeOnly {
			t.Fatalf("unexpected type-only item: %+v", item)
		}
		names = append(names, src[item.LocalRange.StartByte:item.LocalRange.EndByte])
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("got local names %q, want %q", names, want)
	}
}
