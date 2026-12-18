package main

import "testing"

func TestSettlementReferenceValidation(t *testing.T) {
	for _, value := range []string{"ABC12345","QWERTY9","12345678901234567890"} {
		if !settlementReferencePattern.MatchString(value) { t.Errorf("expected valid reference %q",value) }
	}
	for _, value := range []string{"","1234","abc123","REF-12345","123456789012345678901"} {
		if settlementReferencePattern.MatchString(value) { t.Errorf("expected invalid reference %q",value) }
	}
}
