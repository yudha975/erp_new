package requests

import (
	"errors"
	"strings"
	"testing"
)

// TestValidateFlows pins the client rule: anybody may submit, but a request may
// only ever be routed to HR, Superadmin or Owner. A chain naming anyone else must
// be refused when it is saved, not discovered when somebody cannot act on it.
func TestValidateFlows(t *testing.T) {
	cases := []struct {
		name    string
		flows   map[string][]string
		wantErr bool
	}{
		{"default chains", DefaultFlows(), false},
		{"claim straight to owner", map[string][]string{TypeClaim: {"owner"}}, false},
		{"claim ending at HR", map[string][]string{TypeClaim: {"hr_admin"}}, true},
		{"staff cannot approve", map[string][]string{TypeLeave: {"staff"}}, true},
		{"technician cannot approve", map[string][]string{TypeKasbon: {"technician"}}, true},
		{"admin_cs cannot approve", map[string][]string{TypeClaim: {"admin_cs"}}, true},
		{"bad role in the middle", map[string][]string{TypeLeave: {"hr_admin", "freelance", "owner"}}, true},
		{"empty chain routes to nobody", map[string][]string{TypeLeave: {}}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateFlows(tc.flows)
			if tc.wantErr && err == nil {
				t.Fatalf("expected a refusal, got none")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected refusal: %v", err)
			}
			if tc.wantErr && !errors.Is(err, ErrBadApprover) {
				t.Fatalf("error should be ErrBadApprover, got %v", err)
			}
		})
	}
}

func TestValidateFlowsMessageNamesTheRole(t *testing.T) {
	err := ValidateFlows(map[string][]string{TypeLeave: {"technician"}})
	if err == nil {
		t.Fatal("expected an error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "Teknisi") {
		t.Fatalf("message should name the refused role, got %q", msg)
	}
	if !strings.Contains(msg, "HR") {
		t.Fatalf("message should say who may approve, got %q", msg)
	}
}

// TestEveryTypeEndsWithOwner pins the client rule: nothing is closed on HR's word
// alone, and a type may be configured as owner-only so HR is skipped.
func TestEveryTypeEndsWithOwner(t *testing.T) {
	for _, requestType := range []string{TypeLeave, TypeClaim, TypeKasbon} {
		if got := FinalApprover(requestType); got != "owner" {
			t.Fatalf("%s must close with the owner, got %q", requestType, got)
		}

		if err := ValidateFlows(map[string][]string{requestType: {"hr_admin", "owner"}}); err != nil {
			t.Fatalf("%s HR then owner must be accepted: %v", requestType, err)
		}
		if err := ValidateFlows(map[string][]string{requestType: {"owner"}}); err != nil {
			t.Fatalf("%s owner-only must be accepted: %v", requestType, err)
		}

		err := ValidateFlows(map[string][]string{requestType: {"hr_admin"}})
		if err == nil {
			t.Fatalf("%s ending at HR must be refused", requestType)
		}
		if !errors.Is(err, ErrBadApprover) || !strings.Contains(err.Error(), "persetujuan akhir") {
			t.Fatalf("%s: message should explain the missing final approval, got %v", requestType, err)
		}
	}
}

// TestOwnerMustBeLast keeps a chain from leaving unreachable levels after the owner.
func TestOwnerMustBeLast(t *testing.T) {
	err := ValidateFlows(map[string][]string{TypeLeave: {"owner", "hr_admin"}})
	if err == nil || !strings.Contains(err.Error(), "tingkat terakhir") {
		t.Fatalf("owner before HR must be refused, got %v", err)
	}
}

func TestApproverRoles(t *testing.T) {
	roles := ApproverRoles()
	if len(roles) != 2 || roles[0] != "hr_admin" || roles[1] != "owner" {
		t.Fatalf("approvers must be HR and owner, got %v", roles)
	}
}

// TestOwnerMayApproveAtAnyLevel documents the override the client asked for: the
// owner can close a submission at the first step, without HR acting first.
func TestOwnerMayApproveAtAnyLevel(t *testing.T) {
	flow := []string{"hr_admin", "owner"}

	if !eligible([]string{"owner"}, flow, 1) {
		t.Fatal("the owner must be able to approve at the first level")
	}
	if !eligible([]string{"owner"}, flow, 2) {
		t.Fatal("the owner must be able to approve at the final level")
	}
	if !eligible([]string{"hr_admin"}, flow, 1) {
		t.Fatal("HR must be able to approve at the first level")
	}
	if eligible([]string{"hr_admin"}, flow, 2) {
		t.Fatal("HR must not decide the final level")
	}
	if eligible([]string{"staff"}, flow, 1) {
		t.Fatal("staff must never approve")
	}
	// A user holding both roles behaves like either of them.
	if !eligible([]string{"hr_admin", "owner"}, flow, 2) {
		t.Fatal("owner role must win at the final level")
	}
}
