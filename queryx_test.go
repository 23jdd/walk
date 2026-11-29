package walk

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

type scanPerson struct {
	Name   string   `wk:"name"`
	Age    *int64   `wk:"age"`
	Score  *float64 `wk:"score"`
	Active *bool    `wk:"active"`
}

func TestQueryFromScansTagsAndNullPointers(t *testing.T) {
	db := newTestDB(t)
	mustQuery(t, db, `CREATE (a:Person {name: "Alice", age: 39, score: 1.5, active: true}),
		(b:Person {name: "Bob"})`)

	var people []scanPerson
	err := db.QueryFrom(&people, context.Background(),
		`MATCH (n:Person) RETURN n.name AS name, n.age AS age, n.score AS score, n.active AS active ORDER BY name`,
		QueryOptions{})
	if err != nil {
		t.Fatalf("QueryFrom: %v", err)
	}
	if len(people) != 2 {
		t.Fatalf("rows=%d want 2", len(people))
	}
	alice, bob := people[0], people[1]
	if alice.Name != "Alice" || alice.Age == nil || *alice.Age != 39 || alice.Score == nil || *alice.Score != 1.5 || alice.Active == nil || !*alice.Active {
		t.Fatalf("alice=%+v", alice)
	}
	if bob.Name != "Bob" || bob.Age != nil || bob.Score != nil || bob.Active != nil {
		t.Fatalf("bob pointers should be nil: %+v", bob)
	}
}

func TestQueryFromPointerSlice(t *testing.T) {
	db := newTestDB(t)
	mustQuery(t, db, `CREATE (a:Person {name: "Alice"})`)

	var people []*scanPerson
	if err := db.QueryFrom(&people, context.Background(), `MATCH (n:Person) RETURN n.name AS name, n.age AS age`, QueryOptions{}); err != nil {
		t.Fatalf("QueryFrom: %v", err)
	}
	if len(people) != 1 || people[0] == nil || people[0].Name != "Alice" || people[0].Age != nil {
		t.Fatalf("people=%#v", people)
	}
}

func TestQueryFromScalarConversions(t *testing.T) {
	db := newTestDB(t)
	type scalars struct {
		I int     `wk:"i"`
		F float64 `wk:"f"`
		B bool    `wk:"b"`
		S string  `wk:"s"`
	}
	var out []scalars
	err := db.QueryFrom(&out, context.Background(), `RETURN 42 AS i, 1.5 AS f, true AS b, "hello" AS s`, QueryOptions{})
	if err != nil {
		t.Fatalf("QueryFrom: %v", err)
	}
	want := scalars{I: 42, F: 1.5, B: true, S: "hello"}
	if len(out) != 1 || !reflect.DeepEqual(out[0], want) {
		t.Fatalf("out=%#v want %#v", out, want)
	}
}

func TestQueryFromNullIntoNonPointerIsZero(t *testing.T) {
	db := newTestDB(t)
	var out []scanPerson
	if err := db.QueryFrom(&out, context.Background(), `RETURN null AS name`, QueryOptions{}); err != nil {
		t.Fatalf("QueryFrom: %v", err)
	}
	if len(out) != 1 || out[0].Name != "" || out[0].Age != nil {
		t.Fatalf("out=%#v", out)
	}
}

func TestQueryFromAppendsAndMatchesUnqualifiedColumn(t *testing.T) {
	db := newTestDB(t)
	mustQuery(t, db, `CREATE (a:Person {name: "Alice"})`)
	out := []scanPerson{{Name: "existing"}}
	if err := db.QueryFrom(&out, context.Background(), `MATCH (n:Person) RETURN n.name`, QueryOptions{}); err != nil {
		t.Fatalf("QueryFrom: %v", err)
	}
	if len(out) != 2 || out[0].Name != "existing" || out[1].Name != "Alice" {
		t.Fatalf("out=%#v", out)
	}
}

func TestQueryFromRejectsBadDestinations(t *testing.T) {
	db := newTestDB(t)
	cases := []any{
		nil,
		[]scanPerson{},
		(*[]scanPerson)(nil),
		new(int),
		new([]int),
	}
	for _, dest := range cases {
		if err := db.QueryFrom(dest, context.Background(), `RETURN 1 AS name`, QueryOptions{}); err == nil {
			t.Fatalf("expected error for %T", dest)
		}
	}
}

func TestQueryFromUsesDBAndJSONFallbackTags(t *testing.T) {
	db := newTestDB(t)
	type tagged struct {
		A string `db:"a"`
		B string `json:"b"`
		C string
	}
	var out []tagged
	if err := db.QueryFrom(&out, context.Background(), `RETURN "x" AS a, "y" AS b, "z" AS C`, QueryOptions{}); err != nil {
		t.Fatalf("QueryFrom: %v", err)
	}
	if len(out) != 1 || out[0].A != "x" || out[0].B != "y" || out[0].C != "z" {
		t.Fatalf("out=%#v", out)
	}
}

func TestQueryFromReturnsQueryError(t *testing.T) {
	db := newTestDB(t)
	var out []scanPerson
	err := db.QueryFrom(&out, context.Background(), `MATCH (n`, QueryOptions{})
	if err == nil || !strings.Contains(err.Error(), "line") {
		t.Fatalf("expected positioned parse error, got %v", err)
	}
}
