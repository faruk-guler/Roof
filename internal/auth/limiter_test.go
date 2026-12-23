package auth

import (
	"fmt"
	"testing"
)

func TestLoginLimiterLocksPerUserAndAddress(t *testing.T) {
	const addr = "192.0.2.10"
	for i := 0; i < maxUserAttempts; i++ {
		if wait := BeginLogin(addr, "root"); wait != 0 {
			t.Fatalf("attempt %d was blocked too early", i+1)
		}
	}
	if BeginLogin(addr, "root") == 0 {
		t.Fatal("the account must be locked after repeated failures")
	}
	if BeginLogin("192.0.2.11", "root") != 0 {
		t.Error("another address must not be locked out")
	}
	if BeginLogin(addr, "other") != 0 {
		t.Error("another username must still be allowed")
	}
}

func TestLoginLimiterSuccessClearsFailures(t *testing.T) {
	const addr = "192.0.2.20"
	for i := 0; i < 40; i++ {
		if BeginLogin(addr, "root") != 0 {
			t.Fatalf("successful sign-ins must not add up to a lock (round %d)", i)
		}
		LoginSucceeded(addr, "root")
	}
}

func TestLoginLimiterStopsUsernameSpraying(t *testing.T) {
	const addr = "192.0.2.30"
	for i := 0; i < maxAddrAttempts; i++ {
		BeginLogin(addr, fmt.Sprintf("user%d", i))
	}
	if BeginLogin(addr, "one-more") == 0 {
		t.Fatal("an address trying many usernames must be locked")
	}
}
