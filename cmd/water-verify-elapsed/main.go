// Command water-verify-elapsed checks a published duration against a read-only fixture.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/DADAFSAF/water/internal/acceptance"
)

func main() {
	base := flag.String("base", "http://127.0.0.1:8096", "Water service base URL")
	project := flag.String("project", "", "Water project ID")
	publication := flag.String("publication", "", "published metric UUID")
	manifest := flag.String("manifest", "", "independent JSON acceptance cases")
	rounds := flag.Int("rounds", 1, "complete passes over the same manifest (1..1000)")
	pause := flag.Duration("pause", time.Second, "delay between queries in repeated mode (100ms..1m)")
	flag.Parse()
	if err := run(*base, *project, *publication, *manifest, *rounds, *pause); err != nil {
		log.Fatal(err)
	}
}

func run(base, project, publication, manifest string, rounds int, pause time.Duration) error {
	if rounds < 1 || rounds > 1000 || pause < 100*time.Millisecond || pause > time.Minute {
		return fmt.Errorf("rounds must be 1..1000 and pause must be 100ms..1m")
	}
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
	return replay(verifier, plan, rounds, pause)
}

// Reuse the validated plan and pinned publication across all requests.
// Only one request is in flight. A mismatch stops the replay immediately.
func replay(verifier *acceptance.ElapsedVerifier, plan acceptance.ElapsedPlan, rounds int, pause time.Duration) error {
	started := time.Now()
	var slowest time.Duration
	completed := 0
	for round := 1; round <= rounds; round++ {
		for _, c := range plan.Cases {
			if rounds > 1 && completed > 0 {
				time.Sleep(pause)
			}
			start := time.Now()
			if err := verifier.Verify(context.Background(), c); err != nil {
				if rounds == 1 {
					return fmt.Errorf("%s: %w", c.Name, err)
				}
				return fmt.Errorf("%s: %w (round %d, %d passed)", c.Name, err, round, completed)
			}
			completed++
			slowest = max(slowest, time.Since(start))
			if rounds == 1 {
				fmt.Printf("%s: passed\n", c.Name)
			}
		}
		if rounds > 1 {
			fmt.Printf("round %d/%d: %d passed, elapsed %v, slowest %v\n", round, rounds, completed, time.Since(started), slowest)
		}
	}
	return nil
}
