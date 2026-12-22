package main

import (
	"context"
	"fmt"

	netlifyadapter "spell/indexers/netlify"
	railwayadapter "spell/indexers/railway"
	supabaseadapter "spell/indexers/supabase"
	verceladapter "spell/indexers/vercel"
	"spell/internal/spellbook"
)

func main() {
	vres, err := verceladapter.New().Index(context.Background(), "indexers/vercel/fixtures")
	if err != nil {
		panic(err)
	}
	nres, err := netlifyadapter.New().Index(context.Background(), "indexers/netlify/fixtures")
	if err != nil {
		panic(err)
	}
	rres, err := railwayadapter.New().Index(context.Background(), "indexers/railway/fixtures")
	if err != nil {
		panic(err)
	}
	sres, err := supabaseadapter.New().Index(context.Background(), "indexers/supabase/fixtures")
	if err != nil {
		panic(err)
	}

	dump := func(e spellbook.Entry) {
		fmt.Println(e.ID, "summary:", e.Summary)
		fmt.Println("  synopsis:", e.Synopsis, "usage:", e.Usage)
		fmt.Println("  args:", argsString(e.Args))
	}

	for _, e := range vres.Entries {
		switch e.ID {
		case "vercel":
			dump(e)
		case "vercel:deploy":
			fmt.Println("vercel deploy examples[0..2]:")
			for i := 0; i < 3 && i < len(e.Examples); i++ {
				fmt.Printf("  cmd=%q desc=%q\n", e.Examples[i].Command, e.Examples[i].Description)
			}
		case "vercel:env:add":
			dump(e)
		case "vercel:sandbox:config:current-snapshot":
			fmt.Println("sandbox config current-snapshot flags:", len(e.Flags), "args:", argsString(e.Args))
			for _, f := range e.Flags {
				if f.Name == "vcpus" || f.Name == "timeout" {
					fmt.Printf("  %+v\n", f)
				}
			}
		}
	}
	for _, e := range rres.Entries {
		switch e.ID {
		case "railway:api":
			fmt.Println("railway api args:", argsString(e.Args))
		case "railway:delete":
			for _, f := range e.Flags {
				if f.Name == "2fa-code" {
					fmt.Printf("railway delete 2fa-code: %+v\n", f)
				}
			}
		case "railway:mysql:pitr:backup:create":
			fmt.Println("railway mysql pitr backup create: flags:", len(e.Flags), "synopsis:", e.Synopsis, "summary:", e.Summary)
		}
	}
	for _, e := range sres.Entries {
		switch e.ID {
		case "supabase:functions:deploy":
			fmt.Println("supabase functions deploy args:", argsString(e.Args))
		case "supabase:secrets:set":
			fmt.Println("supabase secrets set args:", argsString(e.Args))
		}
	}
	for _, e := range nres.Entries {
		if e.ID == "netlify:database:migrations:apply" {
			fmt.Println("netlify db migrations apply: summary:", e.Summary, "| synopsis:", e.Synopsis, "| args:", argsString(e.Args), "| flags:", len(e.Flags))
		}
	}
}

func argsString(args []spellbook.Arg) string {
	out := ""
	for _, a := range args {
		out += fmt.Sprintf("{name:%q req:%v var:%v desc:%q} ", a.Name, a.Required, a.Variadic, a.Description)
	}
	return out
}
