package apierr_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestErrorMessageUniqueness scans every production Go file in cmd/ and internal/
// and enforces the strict uniqueness invariant:
//  1. Every errors.New("...") literal is globally unique.
//  2. Every fmt.Errorf("...", ...) format template is globally unique.
//  3. Every HTTP error emission site (failMsg, failJSON, gatewayErr, deny,
//     http.Error, apierr.Write, apierr.WriteNoLog) uses a globally unique
//     message literal/template.
//  4. Every rootOnly(..., action) call uses a unique action label.
//  5. No production return statement emits a bare domain sentinel Err* directly
//     (domain sentinels must be wrapped with a unique contextual fmt.Errorf).
func TestErrorMessageUniqueness(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()

	type site struct {
		pos  string
		kind string
	}
	seenErrors := map[string]site{}
	seenHTTP := map[string]site{}
	seenRootActions := map[string]site{}
	bareSentinels := map[string][]string{}

	record := func(m map[string]site, key, kind, pos string) {
		key = strings.TrimSpace(key)
		if key == "" {
			return
		}
		if prev, exists := m[key]; exists {
			t.Errorf("duplicate %s message %q:\n  first:  %s (%s)\n  second: %s (%s)", kind, key, prev.pos, prev.kind, pos, kind)
			return
		}
		m[key] = site{pos: pos, kind: kind}
	}

	stdlibAllowedSentinels := map[string]bool{
		"http.ErrUseLastResponse": true,
		"ErrUseLastResponse":      true,
		"os.ErrNotExist":          true,
		"sql.ErrNoRows":           true,
		"bufio.ErrBufferFull":     true,
		"http.ErrAbortHandler":    true,
		"http.ErrServerClosed":    true,
		"os.ErrExist":             true,
		"context.DeadlineExceeded": true,
	}

	extractTemplate := func(expr ast.Expr) (string, bool) {
		switch e := expr.(type) {
		case *ast.BasicLit:
			if e.Kind == token.STRING {
				s, err := strconv.Unquote(e.Value)
				return s, err == nil
			}
		case *ast.CallExpr:
			if sel, ok := e.Fun.(*ast.SelectorExpr); ok {
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "fmt" && sel.Sel.Name == "Sprintf" && len(e.Args) > 0 {
					if lit, ok := e.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						s, err := strconv.Unquote(lit.Value)
						return s, err == nil
					}
				}
			}
		}
		return "", false
	}

	fileCount := 0
	for _, top := range []string{"cmd", "internal"} {
		dir := filepath.Join(root, top)
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", rel, err)
			}
			fileCount++

			ast.Inspect(file, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.CallExpr:
					pos := rel + ":" + strconv.Itoa(fset.Position(node.Pos()).Line)
					switch fun := node.Fun.(type) {
					case *ast.SelectorExpr:
						pkg, ok := fun.X.(*ast.Ident)
						if !ok {
							return true
						}
						switch pkg.Name + "." + fun.Sel.Name {
						case "errors.New":
							if len(node.Args) == 1 {
								if s, ok := extractTemplate(node.Args[0]); ok {
									record(seenErrors, s, "errors.New", pos)
								}
							}
						case "fmt.Errorf":
							if len(node.Args) >= 1 {
								if s, ok := extractTemplate(node.Args[0]); ok {
									record(seenErrors, s, "fmt.Errorf", pos)
								}
							}
						case "http.Error":
							if len(node.Args) == 3 {
								if s, ok := extractTemplate(node.Args[1]); ok {
									record(seenHTTP, s, "http.Error", pos)
								}
							}
						case "apierr.Write", "apierr.WriteNoLog":
							if len(node.Args) == 4 {
								if comp, ok := node.Args[3].(*ast.CompositeLit); ok {
									for _, elt := range comp.Elts {
										kv, ok := elt.(*ast.KeyValueExpr)
										if !ok {
											continue
										}
										if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Message" {
											if s, ok := extractTemplate(kv.Value); ok {
												record(seenHTTP, s, pkg.Name+"."+fun.Sel.Name, pos)
											}
										}
									}
								}
							}
						case "fmt.Fprintln", "fmt.Fprintf":
							if len(node.Args) >= 2 {
								if dst, ok := node.Args[0].(*ast.Ident); ok && dst.Name == "errout" {
									if s, ok := extractTemplate(node.Args[1]); ok {
										record(seenErrors, s, "cli.stderr", pos)
									}
								}
							}
						}
					case *ast.Ident:
						switch fun.Name {
						case "failMsg", "failJSON", "deny":
							if len(node.Args) >= 6 {
								if s, ok := extractTemplate(node.Args[5]); ok {
									record(seenHTTP, s, fun.Name, pos)
								}
							}
						case "gatewayErr":
							if len(node.Args) >= 8 {
								if s, ok := extractTemplate(node.Args[7]); ok {
									record(seenHTTP, s, fun.Name, pos)
								}
							}
						case "rootOnly":
							if len(node.Args) >= 4 {
								if s, ok := extractTemplate(node.Args[3]); ok {
									record(seenRootActions, s, "rootOnly", pos)
								}
							}
						case "failure":
							if len(node.Args) >= 4 {
								if name := sentinelName(node.Args[3]); name != "" && !stdlibAllowedSentinels[name] {
									t.Errorf("%s: failure() called with bare sentinel %s; use failMsg or contextualized error", pos, name)
								}
							}
						}
					}

				case *ast.ReturnStmt:
					if len(node.Results) == 0 {
						return true
					}
					last := node.Results[len(node.Results)-1]
					if name := sentinelName(last); name != "" && !stdlibAllowedSentinels[name] {
						pos := rel + ":" + strconv.Itoa(fset.Position(node.Pos()).Line)
						bareSentinels[name] = append(bareSentinels[name], pos)
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	if fileCount < 40 {
		t.Fatalf("expected to scan >=40 Go source files, scanned %d", fileCount)
	}
	for name, positions := range bareSentinels {
		t.Errorf("bare domain sentinel %s returned directly without contextual wrapping at: %s", name, strings.Join(positions, ", "))
	}
	t.Logf("verified uniqueness across %d Go files: %d unique error templates, %d unique HTTP error messages, %d unique rootOnly actions",
		fileCount, len(seenErrors), len(seenHTTP), len(seenRootActions))
}

func sentinelName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		if strings.HasPrefix(e.Name, "Err") && len(e.Name) > 3 {
			return e.Name
		}
	case *ast.SelectorExpr:
		if strings.HasPrefix(e.Sel.Name, "Err") && len(e.Sel.Name) > 3 {
			if pkg, ok := e.X.(*ast.Ident); ok {
				return pkg.Name + "." + e.Sel.Name
			}
			return e.Sel.Name
		}
	}
	return ""
}
