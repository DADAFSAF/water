//go:build integration && order_export

package integration

import (
	"fmt"
	"os"
	"strconv"
	"testing"
)

// TestOrderExport requires the independently started Java bridge.
func TestOrderExport(t *testing.T) {
	port, err := strconv.ParseUint(os.Getenv("WATER_TEST_ORDER_PORT"), 10, 16)
	if err != nil || port == 0 {
		t.Fatal("WATER_TEST_ORDER_PORT required")
	}
	verifyOrderExport(t, fmt.Sprintf("http://127.0.0.1:%d", port), os.Getenv("WATER_TEST_ORDER_SECONDS"))
}
