package commands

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

// ghm is for places where gh cannot be used, so it never runs gh, not even
// when gh is there. Each program it runs is named here.
func TestGhmRunsNoGH(t *testing.T) {
	allowed := map[string]bool{
		"git": true,
		"sh":  true, // the editor of issue list -i
	}
	// browse runs the system's opener of URLs: open, xdg-open and the like.
	variable := map[string]bool{"internal/commands/browse.go": true}

	root := filepath.Join("..", "..")
	found := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != root && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			arg := programArg(call)
			if arg == nil {
				return true
			}
			found++
			name := ""
			if lit, ok := arg.(*ast.BasicLit); ok {
				name, _ = strconv.Unquote(lit.Value)
			}
			if !allowed[name] && !variable[filepath.ToSlash(rel)] {
				t.Errorf("%s runs %q, which is not one of the programs ghm may run", rel, name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found == 0 {
		t.Fatal("found no program that ghm runs, though it runs git")
	}
}

// programArg is the argument of call that names a program, when call is of
// exec.Command, CommandContext or LookPath.
func programArg(call *ast.CallExpr) ast.Expr {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return nil
	}
	if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "exec" {
		return nil
	}
	switch {
	case sel.Sel.Name == "CommandContext" && len(call.Args) > 1:
		return call.Args[1]
	case (sel.Sel.Name == "Command" || sel.Sel.Name == "LookPath") && len(call.Args) > 0:
		return call.Args[0]
	}
	return nil
}
