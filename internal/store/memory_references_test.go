package store

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

type referenceQuery struct {
	t      *testing.T
	action bool
}

func (q referenceQuery) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	q.t.Helper()
	if len(args) != 2 || args[0] != "fixture" || args[1] != q.action || !strings.Contains(sql, "AND NOT ("+validMemoryReferences+")") {
		q.t.Fatalf("reference check lost its binding or grouping: %v %s", args, sql)
	}
	return q
}

func (q referenceQuery) Scan(dest ...any) error {
	*dest[0].(*bool) = true
	return nil
}

func TestMemoryReferencePredicateGrouped(t *testing.T) {
	depth := 0
	for i, c := range validMemoryReferences {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth <= 0 && i < len(validMemoryReferences)-1 {
			t.Fatal("memory and episode checks must form a single predicate")
		}
	}
	if depth != 0 {
		t.Fatal("unbalanced reference predicate")
	}
	for _, action := range []bool{false, true} {
		if ok, err := memoryReferencesCurrent(t.Context(), referenceQuery{t, action}, "fixture", action); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
}
