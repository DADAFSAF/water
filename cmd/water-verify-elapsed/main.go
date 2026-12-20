// Command water-verify-elapsed checks a published duration against a read-only fixture.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/DADAFSAF/water/internal/acceptance"
)

func main() {
	base := flag.String("base", "http://127.0.0.1:8096", "Water service base URL")
	project := flag.String("project", "", "Water project ID")
	publication := flag.String("publication", "", "published metric UUID")
	manifest := flag.String("manifest", "", "independent JSON acceptance cases")
	flag.Parse()
	if err := run(*base, *project, *publication, *manifest); err != nil {
		log.Fatal(err)
	}
}

func run(base, project, publication, manifest string) error {
	input, err := os.Open(manifest)
	if err != nil {
		return err
	}
	defer func() { _ = input.Close() }()
	plan, err := acceptance.ReadElapsedPlan(input)
	if err != nil {
		return err
	}
	verifier, err := acceptance.NewElapsedVerifier(base, project, publication, os.Getenv("WATER_TOKEN"))
	if err != nil {
		return err
	}
	for _, c := range plan.Cases {
		if err := verifier.Verify(context.Background(), c); err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}
		fmt.Printf("%s: passed\n", c.Name)
	}
	return nil
}
