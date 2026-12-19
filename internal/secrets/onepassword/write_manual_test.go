//go:build manual

package onepassword

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"slices"
	"testing"
	"time"

	sdk "github.com/1password/onepassword-sdk-go"

	"github.com/mahe-fi/keyhole/internal/version"
)

// These tests explore whether keyhole can store OAuth refresh tokens in
// 1Password through the desktop app integration (issue #9, ADR 0017). They use
// a random dummy value, never a real token, and log only sizes and timings.
//
// Use a throwaway vault: the tests create, update and delete items tagged
// "keyhole-spike" in it.
//
//	KEYHOLE_TEST_OP_WRITE_VAULT=<vault name> [KEYHOLE_TEST_OP_ACCOUNT=<account>] \
//	  go test -tags manual ./internal/secrets/onepassword -run ManualWrite -v -count=1
//
// TestManualWriteRoundTrip: with the app unlocked. Record whether
// 1Password asked to authorize keyhole, and the logged timings.
//
// TestManualWriteLocked: lock the 1Password app first. Record whether the
// call prompted (unlock or authorization), how long it took and the error.
// Run it twice: once answering the prompt (if any), once dismissing it.

const spikeTag = "keyhole-spike"

func spikeClient(t *testing.T, ctx context.Context) (*sdk.Client, string) {
	t.Helper()
	vaultName := os.Getenv("KEYHOLE_TEST_OP_WRITE_VAULT")
	if vaultName == "" {
		t.Skip("set KEYHOLE_TEST_OP_WRITE_VAULT to a throwaway vault")
	}
	start := time.Now()
	c, err := sdk.NewClient(ctx,
		sdk.WithIntegrationInfo("keyhole", version.Version),
		sdk.WithDesktopAppIntegration(os.Getenv("KEYHOLE_TEST_OP_ACCOUNT")))
	t.Logf("NewClient: %v", time.Since(start))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	start = time.Now()
	vaults, err := c.Vaults().List(ctx)
	t.Logf("Vaults.List: %v", time.Since(start))
	if err != nil {
		t.Fatalf("Vaults.List: %v", err)
	}
	for _, v := range vaults {
		if v.Title == vaultName {
			return c, v.ID
		}
	}
	t.Fatalf("vault %q not found", vaultName)
	return nil, ""
}

func dummyValue(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func concealed(item sdk.Item) string {
	for _, f := range item.Fields {
		if f.ID == "refresh_token" {
			return f.Value
		}
	}
	return ""
}

func TestManualWriteRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	c, vaultID := spikeClient(t, ctx)

	v1 := dummyValue(t)
	start := time.Now()
	item, err := c.Items().Create(ctx, sdk.ItemCreateParams{
		Category: sdk.ItemCategoryAPICredentials,
		VaultID:  vaultID,
		Title:    "keyhole spike " + time.Now().Format(time.RFC3339),
		Tags:     []string{spikeTag},
		Fields: []sdk.ItemField{{
			ID: "refresh_token", Title: "refresh_token",
			FieldType: sdk.ItemFieldTypeConcealed, Value: v1,
		}},
	})
	t.Logf("Items.Create: %v", time.Since(start))
	if err != nil {
		t.Fatalf("Items.Create: %v", err)
	}
	t.Cleanup(func() {
		start := time.Now()
		err := c.Items().Delete(context.Background(), vaultID, item.ID)
		t.Logf("Items.Delete: %v", time.Since(start))
		if err != nil {
			t.Errorf("Items.Delete: %v (delete item %s by hand)", err, item.ID)
		}
	})
	t.Logf("created version %d", item.Version)

	start = time.Now()
	got, err := c.Items().Get(ctx, vaultID, item.ID)
	t.Logf("Items.Get: %v", time.Since(start))
	if err != nil {
		t.Fatalf("Items.Get: %v", err)
	}
	if concealed(got) != v1 {
		t.Fatal("read back a different value after Create")
	}

	v2 := dummyValue(t)
	for i := range got.Fields {
		if got.Fields[i].ID == "refresh_token" {
			got.Fields[i].Value = v2
		}
	}
	start = time.Now()
	put, err := c.Items().Put(ctx, got)
	t.Logf("Items.Put: %v", time.Since(start))
	if err != nil {
		t.Fatalf("Items.Put: %v", err)
	}
	t.Logf("updated version %d", put.Version)

	got, err = c.Items().Get(ctx, vaultID, item.ID)
	if err != nil {
		t.Fatalf("Items.Get after Put: %v", err)
	}
	if concealed(got) != v2 {
		t.Fatal("read back a different value after Put")
	}

	start = time.Now()
	list, err := c.Items().List(ctx, vaultID)
	t.Logf("Items.List: %v (%d items)", time.Since(start), len(list))
	if err != nil {
		t.Fatalf("Items.List: %v", err)
	}
	found := slices.ContainsFunc(list, func(o sdk.ItemOverview) bool {
		return o.ID == item.ID && slices.Contains(o.Tags, spikeTag)
	})
	if !found {
		t.Error("Items.List did not return the created item with its tag")
	}
}

func TestManualWriteLocked(t *testing.T) {
	if os.Getenv("KEYHOLE_TEST_OP_LOCKED") == "" {
		t.Skip("lock the 1Password app, then set KEYHOLE_TEST_OP_LOCKED=1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// Errors are the result here, so they are logged, not fatal.
	start := time.Now()
	c, err := sdk.NewClient(ctx,
		sdk.WithIntegrationInfo("keyhole", version.Version),
		sdk.WithDesktopAppIntegration(os.Getenv("KEYHOLE_TEST_OP_ACCOUNT")))
	t.Logf("NewClient while locked: %v, err=%v", time.Since(start), err)
	if err != nil {
		return
	}
	start = time.Now()
	_, err = c.Vaults().List(ctx)
	t.Logf("Vaults.List while locked: %v, err=%v", time.Since(start), err)
	start = time.Now()
	_, err = c.Vaults().List(ctx)
	t.Logf("second Vaults.List: %v, err=%v", time.Since(start), err)
}
