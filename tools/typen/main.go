// Befehl typen prüft die Typen eines Pakets, auch wenn Pakete, von denen es abhängt, gerade nicht bauen.
//
//	go run ./tools/typen ./internal/api [Dateianfang …]
package main

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
)

const modul = "git.3dns.eu/3DNS/instant-server/"

type lader struct {
	fset   *token.FileSet
	fremd  types.Importer
	fertig map[string]*types.Package
	melde  func(error)
}

func (l *lader) Import(pfad string) (*types.Package, error) {
	rel, ok := strings.CutPrefix(pfad, modul)
	if !ok {
		return l.fremd.Import(pfad)
	}
	if p := l.fertig[pfad]; p != nil {
		return p, nil
	}
	b, err := build.ImportDir(rel, 0)
	if err != nil {
		return nil, err
	}
	var dateien []*ast.File
	for _, n := range b.GoFiles {
		f, err := parser.ParseFile(l.fset, filepath.Join(rel, n), nil, parser.SkipObjectResolution)
		if err != nil {
			l.melde(err)
		}
		if f != nil {
			dateien = append(dateien, f)
		}
	}
	k := types.Config{Importer: l, Error: l.melde}
	p, _ := k.Check(pfad, l.fset, dateien, nil)
	l.fertig[pfad] = p
	return p, nil
}

func main() {
	fset := token.NewFileSet()
	ziel := filepath.Clean(os.Args[1])
	n := 0
	l := &lader{fset: fset, fremd: importer.ForCompiler(fset, "source", nil), fertig: map[string]*types.Package{}}
	l.melde = func(err error) {
		t := err.Error()
		rest, ok := strings.CutPrefix(t, ziel+"/")
		if !ok {
			return
		}
		passt := len(os.Args) < 3
		for _, a := range os.Args[min(2, len(os.Args)):] {
			passt = passt || strings.HasPrefix(rest, a)
		}
		if passt {
			n++
			fmt.Println(t)
		}
	}
	if _, err := l.Import(modul + ziel); err != nil {
		fmt.Println(err)
		os.Exit(2)
	}
	if n > 0 {
		os.Exit(1)
	}
}
