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

	"github.com/saasyville/saasy-cli/internal/testutil"
)

type errorTextRead struct {
	file, decl, expr string
}

// Count occurrences, since a second copy of an old comparison is a new
// decision. Keep each expression independent of line numbers.
var oldErrorTextReads = map[errorTextRead]int{
	{"internal/daemon/checktold.go", "server.sayOfCheck", `c.said[key] == why.Error()`}: 1,
	// A process group check can put a read error in why.
	{"internal/daemon/dead.go", "server.stopSession", `why == groupEmpty`}:                                       1,
	{"internal/run/dead.go", "FailDead", `strings.Contains(failure.Reason, movedOnTheHost)`}:                     1,
	{"internal/vcs/builder.go", "leaseLost", `strings.Split(stderr, "\n")`}:                                      1,
	{"internal/vcs/builder.go", "leaseLost", `strings.Contains(line, "[rejected]")`}:                             1,
	{"internal/vcs/builder.go", "leaseLost", `strings.Contains(line, "stale info")`}:                             1,
	{"internal/vcs/builder.go", "leaseLost", `strings.Contains(line, "[remote rejected]")`}:                      1,
	{"internal/vcs/builder.go", "leaseLost", `strings.Contains(line, "incorrect old value")`}:                    1,
	{"internal/vcs/collect.go", "noRemoteRef", `strings.Contains(ge.Stderr, "couldn't find remote ref")`}:        1,
	{"internal/vcs/lease.go", "Repo.moveLocalRef", `strings.Contains(ge.Stderr, " is at ")`}:                     1,
	{"internal/vcs/lease.go", "Repo.moveLocalRef", `strings.Contains(ge.Stderr, "reference already exists")`}:    1,
	{"internal/vcs/lease.go", "Repo.moveLocalRef", `strings.Contains(ge.Stderr, "unable to resolve reference")`}: 1,
	{"internal/vcs/origin.go", "fetchTried", `refusedRe.MatchString(ge.Stderr)`}:                                 1,
}

func TestProductionCodeMakesNoNewDecisionsOnErrorText(t *testing.T) {
	left := maps.Clone(oldErrorTextReads)
	read, reasons := 0, newReasonTypes()
	root := testutil.ModuleRoot(t)
	if err := testutil.ScanSources(root, func(_ *token.FileSet, _ string, f *ast.File) { reasons.read(f) }); err != nil {
		t.Fatal(err)
	}
	err := testutil.ScanSources(root, func(fset *token.FileSet, file string, f *ast.File) {
		read++
		errorTextDecisions(f, reasons, func(decl string, expr ast.Expr) {
			use := errorTextRead{file, decl, types.ExprString(expr)}
			if left[use] > 0 {
				left[use]--
				return
			}
			t.Errorf("%s in %s decides on %s. Use a typed value or exit code. Where the text is only shown, and nothing else is done by what it says, add the read to oldErrorTextReads with a comment that says where it is shown", fset.PositionFor(expr.Pos(), false), decl, use.expr)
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
		// Whether a text is there is no decision on its words.
		{`_ = err.Error() == ""; _ = "" != s.TrimSpace(ge.Stderr); _ = failure.Reason != ""`, 0},
		{`switch msg := err.Error(); msg { case "": case "gone": }`, 1},
		// Two streams compared are two files.
		{`_ = cmd.Stdout == cmd.Stderr; _ = cmd.Stderr != other.Stderr`, 0},
		{`_ = cmd.Stderr == key`, 1},
		// A name is judged by the value it holds where it is read.
		{`msg := err.Error(); log.Print(msg); msg = key; _ = msg == "a"`, 0},
		{`msg := err.Error(); log.Print(msg); msg, ok := find(key); _ = msg == "a"`, 0},
		{`for { msg := err.Error(); log.Print(msg); msg = key; _ = msg == "a" }`, 0},
		{`msg := key; _ = msg == "a"; msg = err.Error(); log.Print(msg)`, 0},
		{`msg := key; msg = err.Error(); _ = msg == "a"`, 1},
		{`msg := err.Error(); if ok { msg = key }; _ = msg == "a"`, 1},
		{`msg := key; if ok { msg = err.Error() }; _ = msg == "a"`, 1},
		{`msg := err.Error(); msg += key; _ = msg == "a"`, 1},
		{`msg := key; for { _ = msg == "a"; msg = err.Error() }`, 1},
		{`msg := key; is := func() bool { return msg == "a" }; msg = err.Error(); _ = is()`, 1},
		{`msg := key; set := func() { msg = err.Error() }; msg = key; set(); _ = msg == "a"`, 1},
	} {
		src := "package p\nimport s \"strings\"\nfunc check() {\n" + row.body + "\n}\n" +
			"func rejected(text string) bool { return s.Contains(text, key) }"
		if got := decisionsIn(t, src); len(got) != row.want {
			t.Errorf("%s gave %q, want %d decisions", row.body, got, row.want)
		}
	}
}

// A reason that no declaration is found for counts as words.
func TestErrorTextScanPassesOverAReasonThatIsATypeOfItsOwn(t *testing.T) {
	const own = "type RunFailure struct { Reason Cause }\ntype Record struct { Failure *RunFailure }\n"
	const words = "type RunFailure struct { Reason string }\ntype Record struct { Failure *RunFailure }\n"
	for _, row := range []struct {
		name, body, here, elsewhere string
		want                        int
	}{
		{"declared in the file", `var f *RunFailure; _ = f.Reason == gone; _ = rec.Failure.Reason == gone`, own, "", 0},
		{"declared in another package", `var f *ticket.RunFailure; _ = f.Reason == gone; _ = rec.Failure.Reason == gone`, "", own, 0},
		{"a literal of a type declared in another package", `failure := &ticket.RunFailure{}; _ = failure.Reason == gone`, "", own, 0},
		{"a string declared in the file", `var f *RunFailure; _ = f.Reason == gone; _ = rec.Failure.Reason == gone`, words, "", 2},
		{"a string declared in another package", `var f *ticket.RunFailure; _ = f.Reason == gone; _ = rec.Failure.Reason == gone`, "", words, 2},
		{"a string here and a type of its own elsewhere", `var f *RunFailure; _ = f.Reason == gone; _ = rec.Failure.Reason == gone`, words, own, 2},
		{"a name with no type said", `failure := load(); _ = failure.Reason == gone`, "", own, 1},
	} {
		src := "package p\n" + row.here + "func check() {\n" + row.body + "\n}\n"
		if got := decisionsIn(t, src, "package ticket\n"+row.elsewhere); len(got) != row.want {
			t.Errorf("%s: %q, want %d decisions", row.name, got, row.want)
		}
	}
}

func decisionsIn(t *testing.T, src string, others ...string) []string {
	t.Helper()
	reasons := newReasonTypes()
	var first *ast.File
	for i, text := range append([]string{src}, others...) {
		f, err := parser.ParseFile(token.NewFileSet(), "check.go", text, 0)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = f
		}
		reasons.read(f)
	}
	var got []string
	errorTextDecisions(first, reasons, func(_ string, e ast.Expr) {
		got = append(got, types.ExprString(e))
	})
	return got
}

// reasonTypes goes by names, since the scan reads no types: two packages of
// one name are taken for one.
type reasonTypes struct {
	// own is whether the Reason of each struct that has one is a type of its
	// own; holds is what each field named for a failure is declared as.
	own   map[string]bool
	holds map[string][]string
}

func newReasonTypes() reasonTypes {
	return reasonTypes{map[string]bool{}, map[string][]string{}}
}

func (r reasonTypes) read(f *ast.File) {
	for n := range ast.Preorder(f) {
		spec, ok := n.(*ast.TypeSpec)
		if !ok {
			continue
		}
		record, ok := spec.Type.(*ast.StructType)
		if !ok {
			continue
		}
		for _, field := range record.Fields.List {
			declared := typeName(f.Name.Name, field.Type)
			for _, id := range field.Names {
				if id.Name == "Reason" {
					name := f.Name.Name + "." + spec.Name.Name
					before, had := r.own[name]
					r.own[name] = declared != "" && (before || !had)
				}
				if strings.HasSuffix(id.Name, "Failure") {
					r.holds[id.Name] = append(r.holds[id.Name], declared)
				}
			}
		}
	}
}

// record is what a type of this name, or where none is declared a field of
// this name, holds.
func (r reasonTypes) record(name, field string) textOrigin {
	own, declared := r.own[name]
	if !declared {
		holds := r.holds[field]
		own = len(holds) > 0 && !slices.ContainsFunc(holds, func(held string) bool { return !r.own[held] })
	}
	if own {
		return valueRecord
	}
	return failureRecord
}

// typeName is a declared type's package and name, "" for a predeclared one,
// such as string, and for one with no name.
func typeName(pkg string, e ast.Expr) string {
	switch x := ast.Unparen(e).(type) {
	case *ast.StarExpr:
		return typeName(pkg, x.X)
	case *ast.SelectorExpr:
		return types.ExprString(x)
	case *ast.Ident:
		if types.Universe.Lookup(x.Name) == nil {
			return pkg + "." + x.Name
		}
	}
	return ""
}

// textOrigin's order counts: where a name may hold one of several, it is taken
// to hold the greatest.
type textOrigin uint8

const (
	unrelated textOrigin = iota
	valueRecord
	failureRecord
	message
)

type given struct {
	from   []ast.Expr
	source textOrigin
	// end is where it is given, and over the block it is then given in on
	// every way through; nil where it may leave the value before it.
	end  token.Pos
	over ast.Node
}

type origins struct {
	pkg     string
	reasons reasonTypes
	names   map[*ast.Object][]*given
	loops   []ast.Node
	inner   []*ast.FuncLit
}

func covers(n ast.Node, at token.Pos) bool { return n != nil && n.Pos() <= at && at <= n.End() }

// captured is whether a function literal inside obj's scope holds at, where
// no order of the source says when it runs.
func (o *origins) captured(obj *ast.Object, at token.Pos) bool {
	return slices.ContainsFunc(o.inner, func(fn *ast.FuncLit) bool { return covers(fn, at) && !covers(fn, obj.Pos()) })
}

// held is what name may hold where it stands: the last value it was given on
// every way there, any given since on some way, and one given later in a loop
// that comes round to it.
func (o *origins) held(name *ast.Ident) textOrigin {
	at, values := name.Pos(), o.names[name.Obj]
	if len(values) == 0 {
		return unrelated
	}
	anywhere, last := o.captured(name.Obj, at), token.NoPos
	for _, v := range values {
		if v.end <= at && v.over != nil && covers(v.over, at) {
			last = max(last, v.end)
		}
	}
	source := unrelated
	for _, v := range values {
		reaches := anywhere || o.captured(name.Obj, v.end) || last <= v.end && v.end <= at || slices.ContainsFunc(o.loops, func(loop ast.Node) bool {
			return v.end > at && covers(loop, at) && covers(loop, v.end) && !covers(loop, last)
		})
		if reaches {
			source = max(source, v.source)
		}
	}
	return source
}

func (o *origins) of(e ast.Expr) textOrigin {
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		if source := o.held(x); source != unrelated {
			return source
		}
		if x.Name == "failure" || strings.HasSuffix(x.Name, "Failure") {
			return o.reasons.record(o.pkg+"."+x.Name, "")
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
			return o.reasons.record(types.ExprString(x), x.Sel.Name)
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
func messageOrigins(f *ast.File, reasons reasonTypes) *origins {
	o := &origins{pkg: f.Name.Name, reasons: reasons, names: map[*ast.Object][]*given{}}
	give := func(name ast.Expr, end token.Pos, over ast.Node, from ...ast.Expr) {
		if id, ok := name.(*ast.Ident); ok && id.Obj != nil {
			o.names[id.Obj] = append(o.names[id.Obj], &given{from: from, end: end, over: over})
		}
	}
	ast.PreorderStack(f, nil, func(n ast.Node, stack []ast.Node) bool {
		over := blockOf(n, stack)
		switch x := n.(type) {
		case *ast.FuncLit:
			o.inner = append(o.inner, x)
		case *ast.ForStmt:
			o.loops = append(o.loops, x)
		case *ast.Field:
			for _, id := range x.Names {
				give(id, x.End(), over, x.Type)
			}
		case *ast.ValueSpec:
			for i, id := range x.Names {
				from := []ast.Expr{x.Type}
				if i < len(x.Values) {
					from = append(from, x.Values[i])
				}
				give(id, x.End(), over, from...)
			}
		case *ast.AssignStmt:
			if x.Tok != token.ASSIGN && x.Tok != token.DEFINE {
				over = nil
			}
			for i, lhs := range x.Lhs {
				if len(x.Lhs) == len(x.Rhs) {
					give(lhs, x.End(), over, x.Rhs[i])
				} else {
					give(lhs, x.End(), over)
				}
			}
		case *ast.RangeStmt:
			o.loops = append(o.loops, x)
			give(x.Value, x.X.End(), x.Body, x.X)
		case *ast.CallExpr:
			id, ok := x.Fun.(*ast.Ident)
			if !ok || id.Obj == nil {
				return true
			}
			fn, ok := id.Obj.Decl.(*ast.FuncDecl)
			if !ok || fn.Type.Results.NumFields() != 1 || types.ExprString(fn.Type.Results.List[0].Type) != "bool" {
				return true
			}
			i := 0
			for _, field := range fn.Type.Params.List {
				for _, param := range field.Names {
					if i < len(x.Args) {
						give(param, field.End(), nil, x.Args[i])
					}
					i++
				}
			}
		}
		return true
	})
	for changed := true; changed; {
		changed = false
		for _, values := range o.names {
			for _, v := range values {
				for _, e := range v.from {
					if source := o.of(e); source > v.source {
						v.source, changed = source, true
					}
				}
			}
		}
	}
	return o
}

// blockOf is the innermost block n runs in, each of its statements after the
// one before it; nil for what a loop does between two rounds.
func blockOf(n ast.Node, stack []ast.Node) ast.Node {
	for _, around := range slices.Backward(stack) {
		switch x := around.(type) {
		case *ast.BlockStmt, *ast.CaseClause, *ast.CommClause, *ast.FuncDecl, *ast.FuncLit, *ast.File:
			return x
		case *ast.ForStmt:
			if x.Post == n {
				return nil
			}
		}
	}
	return nil
}

func textSearch(name string) bool {
	switch name {
	case "Equal", "EqualFold", "Compare", "HasPrefix", "HasSuffix", "Count", "Cut", "CutPrefix", "CutSuffix", "TrimPrefix", "TrimSuffix", "Match", "MatchString", "MatchReader":
		return true
	}
	return strings.HasPrefix(name, "Contains") || strings.HasPrefix(name, "Index") || strings.HasPrefix(name, "Split") ||
		strings.HasPrefix(name, "LastIndex") || strings.HasPrefix(name, "Find")
}

func errorTextDecisions(f *ast.File, reasons reasonTypes, report func(string, ast.Expr)) {
	o := messageOrigins(f, reasons)
	isMessage := func(e ast.Expr) bool { return o.of(e) == message }
	// Beside nil or an empty text, a comparison asks only whether there is one.
	isNone := func(e ast.Expr) bool {
		switch x := ast.Unparen(e).(type) {
		case *ast.Ident:
			return x.Obj == nil && x.Name == "nil"
		case *ast.BasicLit:
			return x.Value == `""` || x.Value == "``"
		}
		return false
	}
	isStream := func(e ast.Expr) bool {
		x, ok := ast.Unparen(e).(*ast.SelectorExpr)
		return ok && (x.Sel.Name == "Stdout" || x.Sel.Name == "Stderr")
	}
	for _, part := range topLevel(f) {
		for n := range ast.Preorder(part.node) {
			switch x := n.(type) {
			case *ast.BinaryExpr:
				switch x.Op {
				case token.EQL, token.NEQ, token.LSS, token.GTR, token.LEQ, token.GEQ:
					if !isNone(x.X) && !isNone(x.Y) && !(isStream(x.X) && isStream(x.Y)) && (isMessage(x.X) || isMessage(x.Y)) {
						report(part.decl, x)
					}
				}
			case *ast.SwitchStmt:
				if x.Tag == nil {
					continue
				}
				for _, clause := range x.Body.List {
					for _, e := range clause.(*ast.CaseClause).List {
						if !isNone(e) && (isMessage(x.Tag) || isMessage(e)) {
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
