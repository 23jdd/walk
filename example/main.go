package main

import (
	"context"
	"fmt"

	"github.com/23jdd/walk"
)

type Person struct {
	Name string  `wk:"name"`
	Bio  *string `wk:"bio"`
}

func main() {
	db, err := walk.Open("graph.db")
	if err != nil {
		panic(err)
	}
	defer db.Close()

	ctx := context.Background()
	if _, err := db.Exec(ctx, `MATCH (a:Person) SET a.bio = "What can I say"`); err != nil {
		panic(err)
	}

	var people []Person
	if err := db.QueryFrom(&people, ctx,
		`MATCH (a:Person) RETURN a.name AS name, a.bio AS bio ORDER BY name`,
		walk.QueryOptions{}); err != nil {
		panic(err)
	}
	for _, p := range people {
		if p.Bio == nil {
			fmt.Printf("%s: bio=<nil>\n", p.Name)
			continue
		}
		fmt.Printf("%s: bio=%q\n", p.Name, *p.Bio)
	}
}
