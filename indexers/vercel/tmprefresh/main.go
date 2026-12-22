package main

import (
	"context"
	"fmt"
	"os"

	netlifyadapter "spell/indexers/netlify"
	railwayadapter "spell/indexers/railway"
	supabaseadapter "spell/indexers/supabase"
	verceladapter "spell/indexers/vercel"
)

func main() {
	tool := os.Args[1]
	fixtureDir := os.Args[2]
	logf := func(format string, args ...any) {
		fmt.Printf(format+"\n", args...)
	}
	var err error
	switch tool {
	case "vercel":
		err = verceladapter.New().(interface {
			Refresh(ctx context.Context, fixtureDir string, logf func(string, ...any)) error
		}).Refresh(context.Background(), fixtureDir, logf)
	case "netlify":
		err = netlifyadapter.New().(interface {
			Refresh(ctx context.Context, fixtureDir string, logf func(string, ...any)) error
		}).Refresh(context.Background(), fixtureDir, logf)
	case "railway":
		err = railwayadapter.New().(interface {
			Refresh(ctx context.Context, fixtureDir string, logf func(string, ...any)) error
		}).Refresh(context.Background(), fixtureDir, logf)
	case "supabase":
		err = supabaseadapter.New().(interface {
			Refresh(ctx context.Context, fixtureDir string, logf func(string, ...any)) error
		}).Refresh(context.Background(), fixtureDir, logf)
	default:
		err = fmt.Errorf("unknown tool %q", tool)
	}
	if err != nil {
		fmt.Println("refresh error:", err)
		os.Exit(1)
	}
}
