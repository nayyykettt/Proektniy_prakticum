package app

import (
	"errors"
	"teampulse/internal/domain"
	"testing"
)

func TestReviewAccessUsesImmutableAccountID(t *testing.T) {
	a, p := reviewFixture(t, 1)
	ctx := t.Context()
	u, err := a.Store.CreateUser(ctx, "reviewer-auth", "test")
	if err != nil {
		t.Fatal(err)
	}
	other, err := a.Store.CreateUser(ctx, "other-auth", "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.ReviewFlow(ctx, p, "owner", true, FlowRequest{Action: "member", Member: Profile{Login: "a", Name: "A", User: u.Login}}); err != nil {
		t.Fatal(err)
	}
	if !a.ReviewAccess(ctx, p.ID, u.ID, false) || a.ReviewAccess(ctx, p.ID, other.ID, false) {
		t.Fatal("member access not isolated")
	}
	// Simulate a new identity with the old login: neither matching name nor
	// a case-folded variation may recover the old binding.
	other.Login = u.Login
	if _, err = a.ReviewFlowForUser(ctx, p, other, false, FlowRequest{}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("same-login access: %v", err)
	}
	if _, err = a.ReviewFlowForUser(ctx, p, u, false, FlowRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err = a.ReviewFlowForUser(ctx, p, other, true, FlowRequest{}); err != nil {
		t.Fatal("owner denied", err)
	}
}
