package analyze

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"sort"
	"strconv"
	"strings"
)

const (
	maxStructFields     = 6
	maxInterfaceMethods = 6
	maxLiteralRunes     = 60
	maxDocRunes         = 140
)

func extractGoFile(fi *FileInfo) string {
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, fi.RelPath, fi.Content, parser.ParseComments)
	if err != nil {
		return ""
	}

	fi.Imports = extractGoImports(parsed)

	for _, decl := range parsed.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if sym, ok := extractGoFunc(fset, fi.BaseName, d); ok {
				fi.Symbols = append(fi.Symbols, sym)
			}
		case *ast.GenDecl:
			fi.Symbols = append(fi.Symbols, extractGoGenDecl(fset, fi.BaseName, d)...)
		}
	}

	return parsed.Name.Name
}

func extractGoImports(f *ast.File) []string {
	seen := make(map[string]bool, len(f.Imports))
	imports := make([]string, 0, len(f.Imports))
	for _, imp := range f.Imports {
		val, err := strconv.Unquote(imp.Path.Value)
		if err != nil || seen[val] {
			continue
		}
		seen[val] = true
		imports = append(imports, val)
	}
	sort.Strings(imports)
	return imports
}

func extractGoFunc(fset *token.FileSet, baseName string, d *ast.FuncDecl) (Symbol, bool) {
	if !ast.IsExported(d.Name.Name) {
		return Symbol{}, false
	}

	kind := "func"
	name := d.Name.Name
	if d.Recv != nil && len(d.Recv.List) > 0 {
		recvBase, recvDisplay := receiverTypeName(fset, d.Recv.List[0].Type)
		if !ast.IsExported(recvBase) {
			return Symbol{}, false
		}
		kind = "method"
		name = recvDisplay + "." + d.Name.Name
	}

	sigDecl := &ast.FuncDecl{
		Recv: d.Recv,
		Name: d.Name,
		Type: d.Type,
	}
	return Symbol{
		Name:      name,
		Kind:      kind,
		Signature: collapseSpaces(formatASTNode(fset, sigDecl)),
		File:      baseName,
		Line:      fset.Position(d.Pos()).Line,
		Doc:       firstSentence(d.Doc.Text()),
	}, true
}

func receiverTypeName(fset *token.FileSet, expr ast.Expr) (string, string) {
	isPtr := false
	if star, ok := expr.(*ast.StarExpr); ok {
		isPtr = true
		expr = star.X
	}
	for {
		switch t := expr.(type) {
		case *ast.IndexExpr:
			expr = t.X
		case *ast.IndexListExpr:
			expr = t.X
		default:
			base := formatASTNode(fset, expr)
			if isPtr {
				return base, "(*" + base + ")"
			}
			return base, base
		}
	}
}

func extractGoGenDecl(fset *token.FileSet, baseName string, d *ast.GenDecl) []Symbol {
	switch d.Tok {
	case token.TYPE:
		return extractGoTypes(fset, baseName, d)
	case token.CONST, token.VAR:
		return extractGoValues(fset, baseName, d)
	default:
		return nil
	}
}

func extractGoTypes(fset *token.FileSet, baseName string, d *ast.GenDecl) []Symbol {
	var syms []Symbol
	for _, spec := range d.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok || !ast.IsExported(ts.Name.Name) {
			continue
		}
		doc := ts.Doc.Text()
		if doc == "" && len(d.Specs) == 1 {
			doc = d.Doc.Text()
		}
		kind, sig := formatGoTypeSpec(fset, ts)
		syms = append(syms, Symbol{
			Name:      ts.Name.Name,
			Kind:      kind,
			Signature: sig,
			File:      baseName,
			Line:      fset.Position(ts.Pos()).Line,
			Doc:       firstSentence(doc),
		})
	}
	return syms
}

func formatGoTypeSpec(fset *token.FileSet, ts *ast.TypeSpec) (string, string) {
	typeParams := ""
	if ts.TypeParams != nil {
		typeParams = formatASTNode(fset, ts.TypeParams)
	}

	switch t := ts.Type.(type) {
	case *ast.StructType:
		return "struct", formatGoStruct(fset, ts.Name.Name+typeParams, t)
	case *ast.InterfaceType:
		return "interface", formatGoInterface(fset, ts.Name.Name+typeParams, t)
	default:
		assign := " "
		if ts.Assign.IsValid() {
			assign = " = "
		}
		return "type", fmt.Sprintf("type %s%s%s%s", ts.Name.Name, typeParams, assign, collapseSpaces(formatASTNode(fset, ts.Type)))
	}
}

func formatGoStruct(fset *token.FileSet, name string, st *ast.StructType) string {
	if st.Fields == nil || len(st.Fields.List) == 0 {
		return fmt.Sprintf("type %s struct{}", name)
	}

	var exported []string
	for _, field := range st.Fields.List {
		exported = appendExportedStructFields(fset, field, exported)
	}

	if len(exported) == 0 {
		return fmt.Sprintf("type %s struct { ... }", name)
	}
	if len(exported) > maxStructFields {
		extra := len(exported) - maxStructFields
		exported = append(exported[:maxStructFields], fmt.Sprintf("... (+%d more)", extra))
	}
	return fmt.Sprintf("type %s struct { %s }", name, strings.Join(exported, "; "))
}

func appendExportedStructFields(fset *token.FileSet, field *ast.Field, dst []string) []string {
	fieldType := collapseSpaces(formatASTNode(fset, field.Type))
	tag := ""
	if field.Tag != nil {
		tag = " " + field.Tag.Value
	}
	if len(field.Names) == 0 {
		if isExportedTypeExpr(field.Type) {
			return append(dst, fieldType+tag)
		}
		return dst
	}
	for _, ident := range field.Names {
		if ast.IsExported(ident.Name) {
			dst = append(dst, ident.Name+" "+fieldType+tag)
		}
	}
	return dst
}

func isExportedTypeExpr(expr ast.Expr) bool {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	switch t := expr.(type) {
	case *ast.Ident:
		return ast.IsExported(t.Name)
	case *ast.SelectorExpr:
		return ast.IsExported(t.Sel.Name)
	case *ast.IndexExpr:
		return isExportedTypeExpr(t.X)
	case *ast.IndexListExpr:
		return isExportedTypeExpr(t.X)
	default:
		return false
	}
}

func formatGoInterface(fset *token.FileSet, name string, it *ast.InterfaceType) string {
	if it.Methods == nil || len(it.Methods.List) == 0 {
		return fmt.Sprintf("type %s interface{}", name)
	}

	var methods []string
	for _, m := range it.Methods.List {
		mType := collapseSpaces(formatASTNode(fset, m.Type))
		if len(m.Names) == 0 {
			methods = append(methods, mType)
			continue
		}
		for _, ident := range m.Names {
			sig := strings.TrimPrefix(mType, "func")
			methods = append(methods, ident.Name+sig)
		}
	}
	if len(methods) > maxInterfaceMethods {
		extra := len(methods) - maxInterfaceMethods
		methods = append(methods[:maxInterfaceMethods], fmt.Sprintf("... (+%d more)", extra))
	}
	return fmt.Sprintf("type %s interface { %s }", name, strings.Join(methods, "; "))
}

func extractGoValues(fset *token.FileSet, baseName string, d *ast.GenDecl) []Symbol {
	kind := "var"
	if d.Tok == token.CONST {
		kind = "const"
	}

	var syms []Symbol
	for _, spec := range d.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		syms = append(syms, extractGoValueSpec(fset, baseName, kind, d, vs)...)
	}
	return syms
}

func extractGoValueSpec(fset *token.FileSet, baseName, kind string, d *ast.GenDecl, vs *ast.ValueSpec) []Symbol {
	doc := vs.Doc.Text()
	if doc == "" && len(d.Specs) == 1 {
		doc = d.Doc.Text()
	}
	typeStr := ""
	if vs.Type != nil {
		typeStr = collapseSpaces(formatASTNode(fset, vs.Type))
	}

	var syms []Symbol
	for i, ident := range vs.Names {
		if !ast.IsExported(ident.Name) {
			continue
		}
		valStr := formatInlineValue(fset, vs.Values, i)
		syms = append(syms, Symbol{
			Name:      ident.Name,
			Kind:      kind,
			Signature: formatGoValueSignature(kind, ident.Name, typeStr, valStr),
			File:      baseName,
			Line:      fset.Position(ident.Pos()).Line,
			Doc:       firstSentence(doc),
		})
	}
	return syms
}

func formatInlineValue(fset *token.FileSet, values []ast.Expr, idx int) string {
	if idx >= len(values) {
		return ""
	}
	rawVal := formatASTNode(fset, values[idx])
	if strings.Contains(rawVal, "\n") || len([]rune(rawVal)) > maxLiteralRunes {
		return ""
	}
	return rawVal
}

func formatGoValueSignature(kind, name, typeStr, valStr string) string {
	var b strings.Builder
	b.WriteString(kind)
	b.WriteByte(' ')
	b.WriteString(name)
	if typeStr != "" {
		b.WriteByte(' ')
		b.WriteString(typeStr)
	}
	if valStr != "" {
		b.WriteString(" = ")
		b.WriteString(valStr)
	}
	return b.String()
}

func formatASTNode(fset *token.FileSet, node any) string {
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, fset, node); err != nil {
		return ""
	}
	return buf.String()
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func firstSentence(doc string) string {
	doc = strings.TrimSpace(doc)
	if doc == "" {
		return ""
	}
	var paraLines []string
	for _, line := range strings.Split(doc, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if len(paraLines) > 0 {
				break
			}
			continue
		}
		paraLines = append(paraLines, trimmed)
	}
	text := strings.Join(paraLines, " ")
	if idx := strings.Index(text, ". "); idx != -1 {
		text = text[:idx+1]
	}
	runes := []rune(text)
	if len(runes) > maxDocRunes {
		return strings.TrimSpace(string(runes[:maxDocRunes-3])) + "..."
	}
	return text
}
