//go:build manual

package onepassword

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/1password/onepassword-sdk-go"

	"github.com/keyhole-mcp/keyhole/internal/version"
)

// These tests explore whether keyhole can store OAuth refresh tokens in
// 1Password through the desktop app integration (issue #9, ADRs 0017 and
// 0019). They use random dummy values, never a real token, and log only
// timings, versions, counts and error types.
//
// Use a throwaway vault: the tests create, update and delete items tagged
// "keyhole-spike" in it. Common settings:
//
//	KEYHOLE_TEST_OP_WRITE_VAULT=<vault name>   required
//	KEYHOLE_TEST_OP_ACCOUNT=<account>          required, the desktop account name
//
// TestManualWriteRoundTrip, with the app unlocked:
//
//	go test -tags manual ./internal/secrets/onepassword -run ManualWriteRoundTrip -v -count=1
//
// Record whether 1Password asked to authorize keyhole, the timings, the vault
// type and accessor count, and what a Put of an outdated item did.
//
// TestManualWriteLocked, with the app locked before the test starts:
//
//	KEYHOLE_TEST_OP_LOCKED=1 go test -tags manual ./internal/secrets/onepassword -run ManualWriteLocked -v -count=1
//
// Record whether a new client prompted (unlock or authorization), how long it
// took and the error. Run it three times: answering the prompt, dismissing
// it, and leaving it unanswered until the test stops waiting after 2 minutes.
// For the last run the test stays alive 60 s more: record whether 1Password
// closes the prompt when the test stops waiting, when the process exits, or
// neither.
//
// TestManualWriteAfterLock, starting unlocked: it authorizes, creates an item,
// then waits KEYHOLE_TEST_OP_WAIT (a Go duration) before reading and updating
// the item with the same client. Lock the app during the wait, or let it sit
// idle past 1Password's inactivity timeout (use a wait over 10m), and record
// for each run whether a prompt appeared, the timings and the error types.
// Its cleanup may need a new client, so 1Password may prompt once more at the
// end:
//
//	KEYHOLE_TEST_OP_WAIT=2m go test -tags manual ./internal/secrets/onepassword -run ManualWriteAfterLock -v -count=1 -timeout 30m

const (
	spikeTag     = "keyhole-spike"
	spikeSection = "oauth"
	spikeField   = "refresh_token"
	callTimeout  = 2 * time.Minute
)

func newSpikeClient(ctx context.Context) (*sdk.Client, error) {
	return sdk.NewClient(ctx,
		sdk.WithIntegrationInfo("keyhole", version.Version),
		sdk.WithDesktopAppIntegration(os.Getenv("KEYHOLE_TEST_OP_ACCOUNT")))
}

// spikeClient authorizes a client and finds the vault, logging its type and
// how many accessors it has.
func spikeClient(t *testing.T) (*sdk.Client, string) {
	t.Helper()
	vaultName := os.Getenv("KEYHOLE_TEST_OP_WRITE_VAULT")
	if vaultName == "" {
		t.Skip("set KEYHOLE_TEST_OP_WRITE_VAULT to a throwaway vault")
	}
	if os.Getenv("KEYHOLE_TEST_OP_ACCOUNT") == "" {
		t.Skip("set KEYHOLE_TEST_OP_ACCOUNT to the 1Password account name (desktop auth needs it)")
	}
	ctx := context.Background() // the SDK ignores it; calls are bounded instead
	var c *sdk.Client
	if ok, _ := bounded(t, "NewClient", func() error {
		var err error
		c, err = newSpikeClient(ctx)
		return err
	}); !ok {
		t.FailNow()
	}
	var vaults []sdk.VaultOverview
	if ok, _ := bounded(t, "Vaults.List", func() error {
		var err error
		vaults, err = c.Vaults().List(ctx)
		return err
	}); !ok {
		t.FailNow()
	}
	i := slices.IndexFunc(vaults, func(v sdk.VaultOverview) bool { return v.Title == vaultName })
	if i < 0 {
		t.Fatalf("vault %q not found", vaultName)
	}
	id := vaults[i].ID
	accessors := true
	var v sdk.Vault
	if ok, _ := bounded(t, "Vaults.Get with accessors", func() error {
		var err error
		v, err = c.Vaults().Get(ctx, id, sdk.VaultGetParams{Accessors: &accessors})
		return err
	}); ok {
		t.Logf("vault type %s, %d accessors", v.VaultType, len(v.Access))
		logAccessors(t, c, v.Access)
	} else {
		t.Logf("vault type %s, accessors unknown", vaults[i].VaultType)
	}
	return c, id
}

// logAccessors logs each accessor's type and permission bits, and for a
// group its group type: never names or ids.
func logAccessors(t *testing.T, c *sdk.Client, access []sdk.VaultAccess) {
	t.Helper()
	for i, a := range access {
		kind := string(a.AccessorType)
		if a.AccessorType == sdk.VaultAccessorTypeGroup {
			var g sdk.Group
			if ok, _ := bounded(t, fmt.Sprintf("Groups.Get %d", i), func() error {
				var err error
				g, err = c.Groups().Get(context.Background(), a.AccessorUuid, sdk.GroupGetParams{})
				return err
			}); ok {
				kind += "/" + string(g.GroupType)
			}
		}
		t.Logf("accessor %d: %s, permissions %#x", i, kind, a.Permissions)
	}
}

// bounded runs f in a goroutine and stops waiting after callTimeout, as
// keyhole would: the SDK's desktop calls ignore their context and block. It
// reports whether f succeeded and, if the wait timed out, returns the
// abandoned call's channel so the caller can check later whether it returned.
// The goroutine never logs, so it may outlive the test.
func bounded(t *testing.T, name string, f func() error) (ok bool, abandoned <-chan result) {
	t.Helper()
	done := make(chan result, 1)
	start := time.Now()
	go func() {
		err := f()
		done <- result{err: err, after: time.Since(start)}
	}()
	select {
	case r := <-done:
		t.Logf("%s: %v, %s", name, r.after, errType(r.err))
		return r.err == nil, nil
	case <-time.After(callTimeout):
		t.Logf("%s: no answer after %v", name, callTimeout)
		return false, done
	}
}

// result is a bounded call's outcome and how long after its start it
// returned.
type result struct {
	err   error
	after time.Duration
}

// reportAbandoned logs whether an abandoned call has returned by now, and
// when.
func reportAbandoned(t *testing.T, name string, abandoned <-chan result) {
	t.Helper()
	select {
	case r := <-abandoned:
		t.Logf("%s: the abandoned call returned %v after it started: %s", name, r.after, errType(r.err))
	default:
		t.Logf("%s: the abandoned call is still blocked", name)
	}
}

func dummyValue(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// errType names the error's type without its message, which could in
// principle echo item content.
func errType(err error) string {
	var expired *sdk.DesktopSessionExpiredError
	var auth *sdk.AuthExpiredError
	var rate *sdk.RateLimitExceededError
	switch {
	case err == nil:
		return "no error"
	case errors.As(err, &expired):
		return "DesktopSessionExpiredError"
	case errors.As(err, &auth):
		return "AuthExpiredError"
	case errors.As(err, &rate):
		return "RateLimitExceededError"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return fmt.Sprintf("%T (message withheld, %d bytes, permanentError %v, userDenial %v, markers %q)",
			err, len(err.Error()), permanentError(err), userDenial(err), matchedMarkers(err))
	}
}

// matchedMarkers lists keyhole's own marker strings that err's message
// contains, so the spike shows how an error is classified without its text.
func matchedMarkers(err error) []string {
	msg := strings.ToLower(err.Error())
	var out []string
	for _, list := range [][]string{userDenialMarkers, transientMarkers, permanentMarkers, {"invalid"}, referenceTerms, {"permission denied", "authoriz"}} {
		for _, m := range list {
			if strings.Contains(msg, m) {
				out = append(out, m)
			}
		}
	}
	return out
}

func fieldValue(item sdk.Item) string {
	for _, f := range item.Fields {
		if f.ID == spikeField {
			return f.Value
		}
	}
	return ""
}

func setFieldValue(item *sdk.Item, v string) {
	for i := range item.Fields {
		if item.Fields[i].ID == spikeField {
			item.Fields[i].Value = v
		}
	}
}

func fieldIDs(item sdk.Item) []string {
	ids := make([]string, 0, len(item.Fields))
	for _, f := range item.Fields {
		ids = append(ids, f.ID)
	}
	return ids
}

// createSpikeItem creates an item and registers its deletion.
func createSpikeItem(t *testing.T, c *sdk.Client, vaultID, value string) sdk.Item {
	t.Helper()
	section := spikeSection
	var item sdk.Item
	ok, _ := bounded(t, "Items.Create", func() error {
		var err error
		item, err = c.Items().Create(context.Background(), sdk.ItemCreateParams{
			Category: sdk.ItemCategoryAPICredentials,
			VaultID:  vaultID,
			Title:    "keyhole spike " + time.Now().Format(time.RFC3339),
			Tags:     []string{spikeTag},
			Sections: []sdk.ItemSection{{ID: spikeSection, Title: "OAuth"}},
			Fields: []sdk.ItemField{{
				ID: spikeField, Title: spikeField, SectionID: &section,
				FieldType: sdk.ItemFieldTypeConcealed, Value: value,
			}},
		})
		return err
	})
	if !ok {
		t.FailNow()
	}
	t.Logf("created version %d, field ids %v", item.Version, fieldIDs(item))
	t.Cleanup(func() {
		if ok, _ := bounded(t, "Items.Delete", func() error {
			return c.Items().Delete(context.Background(), vaultID, item.ID)
		}); ok {
			return
		}
		// After a lock or an idle wait the old client may be expired; a new
		// one may prompt again.
		if ok, _ := bounded(t, "Items.Delete with a new client", func() error {
			fresh, err := newSpikeClient(context.Background())
			if err != nil {
				return err
			}
			return fresh.Items().Delete(context.Background(), vaultID, item.ID)
		}); !ok {
			t.Errorf("delete item %s by hand", item.ID)
		}
	})
	return item
}

func TestManualWriteRoundTrip(t *testing.T) {
	c, vaultID := spikeClient(t)
	v1 := dummyValue(t)
	item := createSpikeItem(t, c, vaultID, v1)

	ctx, cancel := context.WithTimeout(context.Background(), 5*callTimeout)
	defer cancel()

	start := time.Now()
	got, err := c.Items().Get(ctx, vaultID, item.ID)
	t.Logf("Items.Get: %v", time.Since(start))
	if err != nil {
		t.Fatalf("Items.Get: %s", errType(err))
	}
	if fieldValue(got) != v1 {
		t.Fatalf("read back a different value after Create; field ids %v", fieldIDs(got))
	}
	outdated := got

	setFieldValue(&got, dummyValue(t))
	want := fieldValue(got)
	start = time.Now()
	put, err := c.Items().Put(ctx, got)
	t.Logf("Items.Put: %v", time.Since(start))
	if err != nil {
		t.Fatalf("Items.Put: %s", errType(err))
	}
	t.Logf("updated version %d", put.Version)

	got, err = c.Items().Get(ctx, vaultID, item.ID)
	if err != nil {
		t.Fatalf("Items.Get after Put: %s", errType(err))
	}
	if fieldValue(got) != want {
		t.Fatal("read back a different value after Put")
	}

	// Concurrent writers (ADR 0019): what does a Put of an outdated item do?
	setFieldValue(&outdated, dummyValue(t))
	start = time.Now()
	stale, err := c.Items().Put(ctx, outdated)
	if err != nil {
		t.Logf("Put of outdated item: %v, rejected: %s", time.Since(start), errType(err))
	} else {
		t.Logf("Put of outdated item: %v, accepted as version %d (last writer wins)", time.Since(start), stale.Version)
	}

	start = time.Now()
	list, err := c.Items().List(ctx, vaultID)
	t.Logf("Items.List: %v (%d items)", time.Since(start), len(list))
	if err != nil {
		t.Fatalf("Items.List: %s", errType(err))
	}
	if !slices.ContainsFunc(list, func(o sdk.ItemOverview) bool {
		return o.ID == item.ID && slices.Contains(o.Tags, spikeTag)
	}) {
		t.Error("Items.List did not return the created item with its tag")
	}
}

func TestManualWriteLocked(t *testing.T) {
	if os.Getenv("KEYHOLE_TEST_OP_LOCKED") == "" {
		t.Skip("lock the 1Password app, then set KEYHOLE_TEST_OP_LOCKED=1")
	}
	if os.Getenv("KEYHOLE_TEST_OP_ACCOUNT") == "" {
		t.Skip("set KEYHOLE_TEST_OP_ACCOUNT to the 1Password account name (desktop auth needs it)")
	}
	// The SDK's desktop calls ignore their context and block, so each call
	// runs in a goroutine and the test stops waiting at callTimeout, as
	// keyhole would. Errors are the result here, so they are logged, not
	// fatal.
	var abandoned <-chan result
	var abandonedName string
	defer func() {
		if abandoned != nil {
			t.Log("stopped waiting; staying alive 60 s: is the prompt still on screen?")
			time.Sleep(60 * time.Second)
			reportAbandoned(t, abandonedName, abandoned)
		}
	}()
	call := func(name string, f func() error) bool {
		ok, a := bounded(t, name+" while locked", f)
		if a != nil {
			abandoned, abandonedName = a, name
		}
		return ok
	}
	var c *sdk.Client
	if !call("NewClient", func() error {
		var err error
		c, err = newSpikeClient(context.Background())
		return err
	}) {
		return
	}
	for i := range 2 {
		if !call(fmt.Sprintf("Vaults.List %d", i+1), func() error {
			_, err := c.Vaults().List(context.Background())
			return err
		}) {
			return
		}
	}
}

func TestManualWriteAfterLock(t *testing.T) {
	wait, err := time.ParseDuration(os.Getenv("KEYHOLE_TEST_OP_WAIT"))
	if err != nil {
		t.Skip("set KEYHOLE_TEST_OP_WAIT to a Go duration, such as 2m or 11m")
	}
	c, vaultID := spikeClient(t)
	item := createSpikeItem(t, c, vaultID, dummyValue(t))

	t.Logf("waiting %v: lock 1Password now, or leave it idle", wait)
	time.Sleep(wait)

	var got sdk.Item
	if ok, a := bounded(t, "Items.Get after wait", func() error {
		var err error
		got, err = c.Items().Get(context.Background(), vaultID, item.ID)
		return err
	}); !ok {
		if a != nil {
			time.Sleep(60 * time.Second)
			reportAbandoned(t, "Items.Get after wait", a)
		}
		return
	}
	setFieldValue(&got, dummyValue(t))
	if _, a := bounded(t, "Items.Put after wait", func() error {
		_, err := c.Items().Put(context.Background(), got)
		return err
	}); a != nil {
		time.Sleep(60 * time.Second)
		reportAbandoned(t, "Items.Put after wait", a)
	}
}
