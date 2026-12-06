package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/igorski89/sgnl-mcp/internal/audit"
)

// Vault: the password manager's (Vaultwarden) organisation, with its
// organisation API key (scope api.organization), as bin/sgnl-vault-sync
// steps 1 and 2 did. The key can only import: members (invited by email,
// revoked when their login is disabled) and the managed groups' members,
// set exactly. It can't read the organisation, create collections or
// confirm members: an owner does those in the vault (Bitwarden hands the
// organisation key over only then), and the results say so.
type Vault struct {
	Base, ClientID, Secret string
	// Groups: vault group → login-server group; everyone in these is a
	// member. Exclude: usernames never made members.
	Groups  map[string]string
	Exclude []string
	HTTP    *http.Client
	Now     func() time.Time

	mu  sync.Mutex
	tok string
	exp time.Time
}

// vaultGroupPrefix: the managed groups' externalId prefix, kept from the
// first sync (2026-11-24) so the existing vault groups are reused.
const vaultGroupPrefix = "keycloak:"

func (v *Vault) token(ctx context.Context) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.tok != "" && v.Now().Before(v.exp) {
		return v.tok, nil
	}
	f := url.Values{"grant_type": {"client_credentials"}, "scope": {"api.organization"},
		"client_id": {v.ClientID}, "client_secret": {v.Secret}}
	req, _ := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(v.Base, "/")+"/identity/connect/token", strings.NewReader(f.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := v.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("the password manager didn't answer: %w", err)
	}
	defer resp.Body.Close()
	var r struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		Error       string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r)
	if resp.StatusCode != 200 || r.AccessToken == "" {
		return "", fmt.Errorf("the password manager refused the organisation key: %d %s", resp.StatusCode, short(r.Error))
	}
	v.tok, v.exp = r.AccessToken, v.Now().Add(time.Duration(max(r.ExpiresIn-30, 0))*time.Second)
	return v.tok, nil
}

// vaultMember, vaultGroup: the import's shapes (Vaultwarden's
// /public/organization/import).
type vaultMember struct {
	Email      string `json:"email"`
	ExternalID string `json:"externalId"`
	Deleted    bool   `json:"deleted"`
}

type vaultGroup struct {
	Name              string   `json:"name"`
	ExternalID        string   `json:"externalId"`
	MemberExternalIDs []string `json:"memberExternalIds"`
}

type vaultImport struct {
	Members           []vaultMember `json:"members"`
	Groups            []vaultGroup  `json:"groups"`
	OverwriteExisting bool          `json:"overwriteExisting"`
}

// importOrg: the only call the organisation key makes. A 401 drops the
// cached token and tries once more (a key rotated in the web vault).
func (v *Vault) importOrg(ctx context.Context, body vaultImport) error {
	err := v.send(ctx, body)
	if err == errVaultToken {
		v.mu.Lock()
		v.tok = ""
		v.mu.Unlock()
		err = v.send(ctx, body)
	}
	if err == errVaultToken {
		return fmt.Errorf("the password manager refused the organisation key's token (401)")
	}
	return err
}

var errVaultToken = fmt.Errorf("vault: token refused")

// check: whether the organisation key is accepted (a token is issued).
func (v *Vault) check(ctx context.Context) error {
	_, err := v.token(ctx)
	return err
}

func (v *Vault) send(ctx context.Context, body vaultImport) error {
	tok, err := v.token(ctx)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(body)
	const path = "/api/public/organization/import"
	req, _ := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(v.Base, "/")+path, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := v.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("the password manager didn't answer: %w", err)
	}
	defer resp.Body.Close()
	audit.Backend(ctx, "vault", "POST", path, resp.StatusCode)
	if resp.StatusCode == 401 {
		return errVaultToken
	}
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		var e struct {
			Message      string `json:"message"`
			ErrorMessage string `json:"errorModel"`
		}
		_ = json.Unmarshal(b, &e)
		msg := e.Message
		if msg == "" {
			msg = strings.TrimSpace(string(b))
		}
		return fmt.Errorf("the password manager refused the import (%d): %s", resp.StatusCode, short(msg))
	}
	return nil
}

// vaultPlan: what the import sends, and the same as lines for people.
type vaultPlan struct {
	body  vaultImport
	lines []string
}

// planVault: the members and groups as the login server has them.
func (t *Tools) planVault(ctx context.Context) (vaultPlan, error) {
	v := t.Vault
	all, err := t.allUsers(ctx)
	if err != nil {
		return vaultPlan{}, fmt.Errorf("the login server didn't answer: %w", err)
	}
	known, err := t.groupNames(ctx)
	if err != nil {
		return vaultPlan{}, err
	}
	people := map[string]apiUser{}
	var p vaultPlan
	for _, vg := range slices.Sorted(maps.Keys(v.Groups)) {
		lg := v.Groups[vg]
		if !slices.Contains(known, lg) {
			return vaultPlan{}, fmt.Errorf("the login server has no group %q (password manager group %s): nothing is sent", lg, vg)
		}
		g := vaultGroup{Name: vg, ExternalID: vaultGroupPrefix + lg, MemberExternalIDs: []string{}}
		for _, u := range all {
			if !slices.Contains(u.Groups, lg) || strings.TrimSpace(u.Email) == "" || slices.Contains(v.Exclude, u.Username) {
				continue
			}
			people[u.Username] = u
			if !u.Disabled {
				g.MemberExternalIDs = append(g.MemberExternalIDs, u.Username)
			}
		}
		slices.Sort(g.MemberExternalIDs)
		p.body.Groups = append(p.body.Groups, g)
		p.lines = append(p.lines, fmt.Sprintf("group %s (from %s): %s", vg, lg, orNone(g.MemberExternalIDs)))
	}
	if len(people) == 0 {
		return vaultPlan{}, fmt.Errorf("the login server lists nobody with an email in %s: nothing is sent", strings.Join(slices.Sorted(maps.Values(v.Groups)), ", "))
	}
	var members, revoked []string
	for _, n := range slices.Sorted(maps.Keys(people)) {
		u := people[n]
		p.body.Members = append(p.body.Members, vaultMember{Email: strings.ToLower(strings.TrimSpace(u.Email)), ExternalID: u.Username, Deleted: u.Disabled})
		if u.Disabled {
			revoked = append(revoked, n)
		} else {
			members = append(members, n)
		}
	}
	p.lines = append([]string{fmt.Sprintf("members (invited by email if new): %s", orNone(members))}, p.lines...)
	if len(revoked) > 0 {
		p.lines = append(p.lines, "revoked (login disabled): "+strings.Join(revoked, ", "))
	}
	return p, nil
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "nobody"
	}
	return strings.Join(s, ", ")
}

// vaultLeft: what only an owner can do, after every import.
const vaultLeft = "An owner still confirms members who accepted their invite, and sets collections and their group access, in the vault (the organisation key can't)."
