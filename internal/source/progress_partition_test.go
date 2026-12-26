package source

import "testing"

func TestBlankPartitionCannotCloseWindow(t *testing.T) {
	end := int64(100)
	for _, partitions := range []WindowProgress{
		{WatermarkUS: &end, Required: []string{" "}, Ready: []string{" "}},
		{WatermarkUS: &end, Required: []string{"A"}, Ready: []string{"A", "  "}},
	} {
		if _, err := partitions.Coverage(end); err == nil {
			t.Fatal("blank partition accepted")
		}
	}
}
