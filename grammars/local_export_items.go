package grammars

import gts "github.com/odvcencio/gotreesitter"

// LocalExportItem identifies one specifier in a local named export clause.
// Range covers the specifier, including an inline type modifier. LocalRange and
// ExportedRange cover the written names and coincide for an unaliased export.
// A quoted alias includes its quotes.
type LocalExportItem struct {
	Range, LocalRange, ExportedRange gts.Range
	TypeOnly                         bool
}

// LocalExportItems returns local named exports in source order for JavaScript,
// TypeScript and TSX. TypeOnly records an explicit statement or specifier
// modifier. Specifiers containing syntax errors are skipped. Use ImportItems
// for re-exports with a module source.
func LocalExportItems(statement *gts.Node, lang *gts.Language) []LocalExportItem {
	if statement == nil || lang == nil {
		return nil
	}
	switch lang.Name {
	case "javascript", "typescript", "tsx":
	default:
		return nil
	}
	if statement.Type(lang) != "export_statement" || statement.ChildByFieldName("source", lang) != nil {
		return nil
	}
	clause := importToken(statement, lang, "export_clause")
	if clause == nil {
		return nil
	}
	typeOnly := importToken(statement, lang, "type") != nil
	var items []LocalExportItem
	for i := 0; i < clause.NamedChildCount(); i++ {
		specifier := clause.NamedChild(i)
		if specifier.Type(lang) != "export_specifier" || specifier.HasError() {
			continue
		}
		local, exported := specifierNames(specifier, lang)
		if local == nil || local.IsMissing() || exported.IsMissing() {
			continue
		}
		items = append(items, LocalExportItem{
			Range: specifier.Range(), LocalRange: local.Range(), ExportedRange: exported.Range(),
			TypeOnly: typeOnly || importToken(specifier, lang, "type") != nil,
		})
	}
	return items
}
