package fixture

import "testing"

func TestPassingSum(t *testing.T) {
	if 3+4 != 7 {
		t.Fatal("wrong sum")
	}
}

func TestRegression(t *testing.T) {
	if got := 3 + 4; got != 8 {
		t.Fatalf("Expected 8, got %d", got)
	}
}
