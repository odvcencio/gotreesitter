package grammars

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

type retiredDispatchRouteReceipt struct {
	name               string
	tree               *gotreesitter.Tree
	incrementalProfile gotreesitter.IncrementalParseProfile
}

func retiredDispatchRouteReceipts(
	t *testing.T,
	lang *gotreesitter.Language,
	baseSource []byte,
) []retiredDispatchRouteReceipt {
	return retiredDispatchRouteReceiptsWithPolicy(t, lang, baseSource, true, "")
}

func retiredDispatchRouteReceiptsAllowCompactFallback(
	t *testing.T,
	lang *gotreesitter.Language,
	baseSource []byte,
) []retiredDispatchRouteReceipt {
	return retiredDispatchRouteReceiptsWithPolicy(t, lang, baseSource, true, "")
}

func retiredDispatchRouteReceiptsAllowCompactFallbackExactSource(
	t *testing.T,
	lang *gotreesitter.Language,
	source []byte,
) []retiredDispatchRouteReceipt {
	return retiredDispatchRouteReceiptsWithPolicy(t, lang, source, false, "")
}

func retiredDispatchRouteReceiptsAllowCompactAndForestFallbackExactSource(
	t *testing.T,
	lang *gotreesitter.Language,
	source []byte,
) []retiredDispatchRouteReceipt {
	return retiredDispatchRouteReceiptsWithPolicy(t, lang, source, false, "")
}

func retiredDispatchRouteReceiptsAllowCompactAndForestFallbackExactSourceWithCoreDigest(
	t *testing.T,
	lang *gotreesitter.Language,
	source []byte,
	expectedCoreDigest string,
) []retiredDispatchRouteReceipt {
	return retiredDispatchRouteReceiptsWithPolicy(t, lang, source, false, expectedCoreDigest)
}

func retiredDispatchRouteReceiptsWithPolicy(
	t *testing.T,
	lang *gotreesitter.Language,
	baseSource []byte,
	appendTrailingNewline bool,
	expectedCoreDigest string,
) []retiredDispatchRouteReceipt {
	t.Helper()

	source := append(append([]byte(nil), baseSource...), '\n')
	if !appendTrailingNewline {
		source = append([]byte(nil), baseSource...)
	}

	productionParser := gotreesitter.NewParser(lang)
	production, err := productionParser.Parse(source)
	if err != nil {
		t.Fatalf("production parse failed: %v", err)
	}
	t.Cleanup(production.Release)

	oldParser := gotreesitter.NewParser(lang)
	oldTree, err := oldParser.Parse(baseSource)
	if err != nil {
		t.Fatalf("incremental base parse failed: %v", err)
	}
	t.Cleanup(oldTree.Release)
	endPoint := pointAtByte(baseSource, len(baseSource))
	edit := gotreesitter.InputEdit{
		StartByte:   uint32(len(baseSource)),
		OldEndByte:  uint32(len(baseSource)),
		NewEndByte:  uint32(len(baseSource)),
		StartPoint:  endPoint,
		OldEndPoint: endPoint,
		NewEndPoint: endPoint,
	}
	if appendTrailingNewline {
		edit.NewEndByte = uint32(len(source))
		edit.NewEndPoint = gotreesitter.Point{Row: endPoint.Row + 1}
	}
	oldTree.Edit(edit)
	incremental, incrementalProfile, err := oldParser.ParseIncrementalProfiled(source, oldTree)
	if err != nil {
		t.Fatalf("incremental parse failed: %v", err)
	}
	t.Cleanup(incremental.Release)

	receipts := []retiredDispatchRouteReceipt{
		{name: "production", tree: production},
		{name: "incremental", tree: incremental, incrementalProfile: incrementalProfile},
	}
	want, err := benchfixtures.InspectGoTree(production.RootNode(), lang)
	if err != nil {
		t.Fatal(err)
	}
	if expectedCoreDigest != "" && want.SHA256 != expectedCoreDigest {
		t.Fatalf("core digest = %s, want %s", want.SHA256, expectedCoreDigest)
	}
	got, inspectErr := benchfixtures.InspectGoTree(incremental.RootNode(), lang)
	if inspectErr != nil {
		t.Fatal(inspectErr)
	}
	if got.SHA256 != want.SHA256 {
		t.Fatalf("incremental digest = %s, want production %s", got.SHA256, want.SHA256)
	}
	return receipts
}

func pointAtByte(source []byte, offset int) gotreesitter.Point {
	var point gotreesitter.Point
	for index, value := range source {
		if index == offset {
			break
		}
		if value == '\n' {
			point.Row++
			point.Column = 0
			continue
		}
		point.Column++
	}
	return point
}
