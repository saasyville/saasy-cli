package config

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"
	"testing"
)

type errorTextRead struct {
	file, decl, expr string
}

// Count occurrences, since a second copy of an old comparison is a new
// decision. Keep each expression independent of line numbers.
var oldErrorTextReads = map[errorTextRead]int{
	{"internal/daemon/checktold.go", "server.sayOfCheck", `c.said[key] == why.Error()`}: 1,
	// A process group check can put a read error in why.
	{"internal/daemon/dead.go", "server.stopSession", `why == ""`}:                                  1,
	{"internal/daemon/dead.go", "server.stopSession", `why == groupEmpty`}:                          1,
	{"internal/run/dead.go", "FailDead", `strings.Contains(failure.Reason, movedOnTheHost)`}:        1,
	{"internal/run/failtopassnights.go", "FailToPassFailure.whole", `failed.Reason != ""`}:          1,
	{"internal/run/round.go", "RoundSources.report", `strings.TrimSpace(rec.Failure.Reason) != ""`}: 1,
	{"internal/ticket/model.go", "RunRecord.Validate", `strings.TrimSpace(r.Failure.Reason) == ""`}: 1,
	// why holds a ticket validation error during conflict resolution.
	{"internal/ticket/replay.go", "Service.replayPulled", `why == ""`}:                                           2,
	{"internal/ticket/service.go", "Service.followConflicts", `why == ""`}:                                       1,
	{"internal/ticket/service.go", "Service.followConflicts", `why != ""`}:                                       1,
	{"internal/vcs/builder.go", "BuilderRepo.Push", `strings.TrimSpace(ge.Stderr) != ""`}:                        1,
	{"internal/vcs/builder.go", "leaseLost", `strings.Split(stderr, "\n")`}:                                      1,
	{"internal/vcs/builder.go", "leaseLost", `strings.Contains(line, "[rejected]")`}:                             1,
	{"internal/vcs/builder.go", "leaseLost", `strings.Contains(line, "stale info")`}:                             1,
	{"internal/vcs/builder.go", "leaseLost", `strings.Contains(line, "[remote rejected]")`}:                      1,
	{"internal/vcs/builder.go", "leaseLost", `strings.Contains(line, "incorrect old value")`}:                    1,
	{"internal/vcs/collect.go", "noRemoteRef", `strings.Contains(ge.Stderr, "couldn't find remote ref")`}:        1,
	{"internal/vcs/git.go", "gitError.Error", `msg == ""`}:                                                       1,
	{"internal/vcs/lease.go", "Repo.pushRefExpecting", `strings.TrimSpace(ge.Stderr) != ""`}:                     1,
	{"internal/vcs/lease.go", "Repo.moveLocalRef", `strings.Contains(ge.Stderr, " is at ")`}:                     1,
	{"internal/vcs/lease.go", "Repo.moveLocalRef", `strings.Contains(ge.Stderr, "reference already exists")`}:    1,
	{"internal/vcs/lease.go", "Repo.moveLocalRef", `strings.Contains(ge.Stderr, "unable to resolve reference")`}: 1,
	{"internal/vcs/origin.go", "fetchTried", `refusedRe.MatchString(ge.Stderr)`}:                                 1,
}

func TestProductionCodeMakesNoNewDecisionsOnErrorText(t *testing.T) {
	left := maps.Clone(oldErrorTextReads)
	read := 0
	err := scanSources(moduleRoot(t), func(fset *token.FileSet, file string, f *ast.File) {
		read++
		errorTextDecisions(f, func(decl string, expr ast.Expr) {
			use := errorTextRead{file, decl, types.ExprString(expr)}
			if left[use] > 0 {
				left[use]--
				return
			}
			t.Errorf("%s in %s decides on %s. Use a typed value or exit code", fset.PositionFor(expr.Pos(), false), decl, use.expr)
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if read == 0 {
		t.Fatal("no production Go files were checked")
	}
	for unused, count := range left {
		if count > 0 {
			t.Errorf("%s in %s dropped %d read(s) of %s. Remove the unused exceptions", unused.file, unused.decl, count, unused.expr)
		}
	}
}

func TestErrorTextScanRecognizesComparisonsAndSearches(t *testing.T) {
	for _, row := range []struct {
		body string
		want int
	}{
		{`_ = err.Error() == "gone"`, 1},
		{`_ = "gone" != (err.Error())`, 1},
		{`switch err.Error() { case "gone": }`, 1},
		{`switch err.Error() { case "gone", "busy": }`, 2},
		{`switch msg { case err.Error(): }`, 1},
		{`_ = s.Contains(s.ToLower(err.Error()), "gone")`, 1},
		{`failure := err.Error(); _ = failure == "gone"`, 1},
		{`_ = s.Compare(fmt.Sprint(err.Error()), key)`, 1},
		{`msg := err.Error(); alias := msg; _ = s.HasSuffix(alias, suffix)`, 1},
		{`var msg string; msg = err.Error(); _ = s.Index(msg, key) >= 0`, 1},
		{`_ = s.EqualFold(key, failure.Reason)`, 1},
		{`_ = s.HasPrefix(rec.Failure.Reason, prefix)`, 1},
		{`f := rec.Failure; _ = f.Reason == why`, 1},
		{`var f *ticket.RunFailure; _ = re.MatchString(f.Reason)`, 1},
		{`_ = re.FindStringIndex(ge.Stderr)`, 1},
		{`_ = bytes.Contains([]byte(ge.Stderr), word)`, 1},
		{`_ = s.Split(ge.Stderr, "gone")`, 1},
		{`_ = s.Contains(ge.Stderr, "a") || s.Contains(ge.Stderr, "b")`, 2},
		{`_ = rejected(ge.Stderr)`, 1},
		{`_ = errors.Is(err, gone); _ = ge.Exit == 1; _ = failure.Stage == stage`, 0},
		{`_ = cmd.Stderr != nil; _ = os.Stderr == file`, 0},
		{`log.Print(err.Error(), ge.Stderr, failure.Reason)`, 0},
		{`_ = outcome.Reason == reasonCode; _ = s.Contains(key, "gone")`, 0},
		{`msg := err.Error(); { msg := key; _ = msg == "a" }; log.Print(msg)`, 0},
		{`_ = "err.Error()"; /* s.Contains(ge.Stderr, "a") */`, 0},
	} {
		src := "package p\nimport s \"strings\"\nfunc check() {\n" + row.body + "\n}\n" +
			"func rejected(text string) bool { return s.Contains(text, key) }"
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "check.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		errorTextDecisions(f, func(_ string, e ast.Expr) {
			got = append(got, types.ExprString(e))
		})
		if len(got) != row.want {
			t.Errorf("%s gave %q, want %d decisions", row.body, got, row.want)
		}
	}
}

type textOrigin uint8

const (
	unrelated textOrigin = iota
	failureRecord
	message
)

type origins map[*ast.Object]textOrigin

func (o origins) of(e ast.Expr) textOrigin {
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		if source, ok := o[x.Obj]; ok {
			return source
		}
		if x.Name == "failure" || strings.HasSuffix(x.Name, "Failure") {
			return failureRecord
		}
	case *ast.SelectorExpr:
		switch {
		case x.Sel.Name == "Stderr":
			if pkg, ok := x.X.(*ast.Ident); ok && pkg.Obj == nil && pkg.Name == "os" {
				return unrelated
			}
			return message
		case x.Sel.Name == "Reason" && o.of(x.X) == failureRecord:
			return message
		case strings.HasSuffix(x.Sel.Name, "Failure"):
			return failureRecord
		}
	case *ast.StarExpr:
		return o.of(x.X)
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			return o.of(x.X)
		}
	case *ast.CompositeLit:
		return o.of(x.Type)
	case *ast.SliceExpr:
		return o.of(x.X)
	case *ast.IndexExpr:
		return o.of(x.X)
	case *ast.BinaryExpr:
		if x.Op == token.ADD && (o.of(x.X) == message || o.of(x.Y) == message) {
			return message
		}
	case *ast.CallExpr:
		if sel, ok := ast.Unparen(x.Fun).(*ast.SelectorExpr); ok && sel.Sel.Name == "Error" && len(x.Args) == 0 {
			return message
		}
		switch callName(x) {
		case "Sprint", "Sprintf", "Sprintln":
			for _, arg := range x.Args {
				if o.of(arg) == message {
					return message
				}
			}
		case "string", "[]byte", "[]rune", "ToLower", "ToUpper", "Trim", "TrimSpace", "TrimLeft", "TrimRight", "Split", "SplitN", "SplitSeq", "Fields", "firstLine":
			if len(x.Args) > 0 {
				return o.of(x.Args[0])
			}
		}
	}
	return unrelated
}

func callName(c *ast.CallExpr) string {
	switch fun := ast.Unparen(c.Fun).(type) {
	case *ast.SelectorExpr:
		return fun.Sel.Name
	case *ast.Ident:
		return fun.Name
	case *ast.ArrayType:
		return types.ExprString(fun)
	}
	return ""
}

// Follow local copies and same-file predicates to a fixed point. A helper
// may precede its caller, and a name may be shadowed in an inner block.
func messageOrigins(f *ast.File) origins {
	o := origins{}
	for changed := true; changed; {
		changed = false
		bind := func(lhs, rhs ast.Expr) {
			id, ok := lhs.(*ast.Ident)
			if !ok || id.Obj == nil || o[id.Obj] != unrelated {
				return
			}
			if origin := o.of(rhs); origin != unrelated {
				o[id.Obj] = origin
				changed = true
			}
		}
		for n := range ast.Preorder(f) {
			switch x := n.(type) {
			case *ast.Field:
				for _, id := range x.Names {
					bind(id, x.Type)
				}
			case *ast.ValueSpec:
				for i, id := range x.Names {
					bind(id, x.Type)
					if i < len(x.Values) {
						bind(id, x.Values[i])
					}
				}
			case *ast.AssignStmt:
				if len(x.Lhs) == len(x.Rhs) {
					for i, lhs := range x.Lhs {
						bind(lhs, x.Rhs[i])
					}
				}
			case *ast.RangeStmt:
				bind(x.Value, x.X)
			case *ast.CallExpr:
				id, ok := x.Fun.(*ast.Ident)
				if !ok || id.Obj == nil {
					continue
				}
				fn, ok := id.Obj.Decl.(*ast.FuncDecl)
				if !ok || fn.Type.Results.NumFields() != 1 || types.ExprString(fn.Type.Results.List[0].Type) != "bool" {
					continue
				}
				i := 0
				for _, field := range fn.Type.Params.List {
					for _, param := range field.Names {
						if i < len(x.Args) {
							bind(param, x.Args[i])
						}
						i++
					}
				}
			}
		}
	}
	return o
}

func textSearch(name string) bool {
	switch name {
	case "Equal", "EqualFold", "Compare", "HasPrefix", "HasSuffix", "Count", "Cut", "CutPrefix", "CutSuffix", "TrimPrefix", "TrimSuffix", "Match", "MatchString", "MatchReader":
		return true
	}
	return strings.HasPrefix(name, "Contains") || strings.HasPrefix(name, "Index") || strings.HasPrefix(name, "Split") ||
		strings.HasPrefix(name, "LastIndex") || strings.HasPrefix(name, "Find")
}

func errorTextDecisions(f *ast.File, report func(string, ast.Expr)) {
	o := messageOrigins(f)
	isMessage := func(e ast.Expr) bool { return o.of(e) == message }
	isNil := func(e ast.Expr) bool {
		id, ok := ast.Unparen(e).(*ast.Ident)
		return ok && id.Obj == nil && id.Name == "nil"
	}
	for _, part := range topLevel(f) {
		for n := range ast.Preorder(part.node) {
			switch x := n.(type) {
			case *ast.BinaryExpr:
				switch x.Op {
				case token.EQL, token.NEQ, token.LSS, token.GTR, token.LEQ, token.GEQ:
					if !isNil(x.X) && !isNil(x.Y) && (isMessage(x.X) || isMessage(x.Y)) {
						report(part.decl, x)
					}
				}
			case *ast.SwitchStmt:
				if x.Tag == nil {
					continue
				}
				for _, clause := range x.Body.List {
					for _, e := range clause.(*ast.CaseClause).List {
						if isMessage(x.Tag) || isMessage(e) {
							report(part.decl, &ast.BinaryExpr{X: x.Tag, Op: token.EQL, Y: e})
						}
					}
				}
			case *ast.CallExpr:
				if textSearch(callName(x)) && slices.ContainsFunc(x.Args, isMessage) {
					report(part.decl, x)
				}
			}
		}
	}
}
