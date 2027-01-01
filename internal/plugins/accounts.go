package plugins

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	maxAccountText   = 500
	maxAccountSecret = 4096
)

var (
	ErrNotForAccounts = errors.New("this plugin does not run for users, or the admin has not allowed it to")
	ErrNeedsWarning   = errors.New("turning this plugin on needs its warning to be acknowledged")
)

// BadSetting names the account field a change got wrong.
type BadSetting struct{ Key, Reason string }

func (e *BadSetting) Error() string { return e.Key + ": " + e.Reason }

// AccountPlugin is a plugin a user may turn on for themselves, as their profile shows it. Secrets never leave the
// server: SecretsSet only says which ones are filled in. Receives is what the admin lets it ask for, Accepted what
// this user agreed to: a plugin that came to want more gets nothing more until they accept it. Local says the plugin
// reaches the server's own network, without where: that address is for the admin alone.
type AccountPlugin struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Version     string          `json:"version"`
	Tier        string          `json:"tier"`
	Icon        string          `json:"icon,omitempty"`
	Receives    []string        `json:"receives"`
	Accepted    []string        `json:"accepted"`
	Local       bool            `json:"local"`
	Fetch       []string        `json:"fetch"`
	Sockets     []string        `json:"sockets"`
	Fields      []Setting       `json:"fields"`
	Enabled     bool            `json:"enabled"`
	Values      map[string]any  `json:"values"`
	SecretsSet  map[string]bool `json:"secretsSet"`
	CanSeal     bool            `json:"canStoreSecrets"`
}

// AccountChange is what a user sends: settings to set (null clears), secrets to set (null clears), and the
// acknowledgement of the warning, needed to turn the plugin on. Accept lists what the plugin may receive from now
// on; left out, a plugin turned on for the first time gets what it plays and nothing else.
type AccountChange struct {
	Settings     map[string]any     `json:"settings"`
	Secrets      map[string]*string `json:"secrets"`
	Acknowledged bool               `json:"acknowledged"`
	Accept       []string           `json:"accept"`
}

// accountPlugin is the plugin id when it runs for users and the admin lets it receive something.
func (m *Manager) accountPlugin(id string) (*Plugin, error) {
	p := m.ByID(id)
	if p == nil || !p.Manifest().ForAccounts() || len(p.Policy().forAccounts()) == 0 {
		return nil, ErrNotForAccounts
	}
	return p, nil
}

// Accounts lists the plugins user may turn on, with what each one receives and what the user already gave it.
func (m *Manager) Accounts(ctx context.Context, user string) ([]AccountPlugin, error) {
	out := []AccountPlugin{}
	for _, p := range m.Active() {
		man, pol := p.Manifest(), p.Policy()
		receives := pol.forAccounts()
		if !man.ForAccounts() || len(receives) == 0 {
			continue
		}
		r, err := m.st.get(ctx, man.ID)
		if err != nil {
			return nil, err
		}
		if r == nil {
			continue
		}
		a := AccountPlugin{ID: man.ID, Name: man.Name, Description: man.Description, Version: man.Version, Tier: r.Tier,
			Icon: IconPath(p.ServiceID, m.IconVersion(p.ServiceID)), Receives: receives, Accepted: []string{},
			Fetch: append([]string{}, pol.Fetch...), Sockets: append([]string{}, pol.Sockets...), Local: pol.Grants(PermLocal),
			Fields: man.AccountSettings(), Values: map[string]any{}, SecretsSet: map[string]bool{}, CanSeal: m.vault.canSeal()}
		row, err := m.st.account(ctx, user, man.ID)
		if err != nil {
			return nil, err
		}
		if row != nil {
			a.Enabled, a.Values, a.Accepted = true, row.Settings, row.Accepted
			if secrets, err := m.vault.open(man.ID, user, row.Sealed); err == nil {
				for k := range secrets {
					a.SecretsSet[k] = true
				}
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// SetAccount turns a plugin on for user, or changes what they gave it. A plugin turned on for the first time needs
// the warning acknowledged. Any change ends the user's session, so the plugin starts again from what they gave now.
func (m *Manager) SetAccount(ctx context.Context, user, id string, c AccountChange) error {
	p, err := m.accountPlugin(id)
	if err != nil {
		return err
	}
	row, err := m.st.account(ctx, user, id)
	if err != nil {
		return err
	}
	if row == nil {
		if !c.Acknowledged {
			return ErrNeedsWarning
		}
		row = &accountRow{User: user, Plugin: id, Settings: map[string]any{}, Accepted: []string{PermPlayback}}
	}
	if c.Accept != nil {
		row.Accepted = accepted(c.Accept, p.Policy())
	}
	fields := p.Manifest().AccountSettings()
	if err := applySettings(fields, row.Settings, c.Settings); err != nil {
		return err
	}
	secrets, err := m.vault.open(id, user, row.Sealed)
	if err != nil {
		secrets = map[string]string{}
	}
	if err := applySecrets(fields, secrets, c.Secrets); err != nil {
		return err
	}
	if row.Sealed, err = m.vault.seal(id, user, secrets); err != nil {
		return err
	}
	if err := m.st.putAccount(ctx, row); err != nil {
		return err
	}
	m.links.set(id, user, row.Accepted)
	m.forgetAccount(id, user)
	return nil
}

// RemoveAccount turns a plugin off for user: their settings and secrets are deleted and their session ends.
func (m *Manager) RemoveAccount(ctx context.Context, user, id string) error {
	if m == nil {
		return ErrNotForAccounts
	}
	if err := m.st.dropAccount(ctx, user, id); err != nil {
		return err
	}
	m.links.drop(id, user)
	m.forgetAccount(id, user)
	return nil
}

// accepted keeps what a user may agree to: a permission the plugin does not ask for yet is not theirs to give.
func accepted(list []string, p Policy) []string {
	out := []string{}
	for _, perm := range accountPermissions {
		if slices.Contains(list, perm) && p.asks(perm) {
			out = append(out, perm)
		}
	}
	return out
}

func field(fields []Setting, key string) *Setting {
	i := slices.IndexFunc(fields, func(s Setting) bool { return s.Key == key })
	if i < 0 {
		return nil
	}
	return &fields[i]
}

func applySettings(fields []Setting, into, change map[string]any) error {
	for k, v := range change {
		f := field(fields, k)
		if f == nil || f.Type == SettingSecret {
			return &BadSetting{k, "not a setting of this plugin"}
		}
		switch t := v.(type) {
		case nil:
			delete(into, k)
		case bool:
			if f.Type != SettingBool {
				return &BadSetting{k, "expected text"}
			}
			into[k] = t
		case string:
			if f.Type != SettingString || len(t) > maxAccountText {
				return &BadSetting{k, fmt.Sprintf("expected a yes or no, or text of at most %d characters", maxAccountText)}
			}
			into[k] = strings.TrimSpace(t)
		default:
			return &BadSetting{k, "expected text or a yes or no"}
		}
	}
	return nil
}

func applySecrets(fields []Setting, into map[string]string, change map[string]*string) error {
	for k, v := range change {
		if f := field(fields, k); f == nil || f.Type != SettingSecret {
			return &BadSetting{k, "not a secret of this plugin"}
		}
		if v == nil {
			delete(into, k)
			continue
		}
		s := strings.TrimSpace(*v)
		if s == "" || len(s) > maxAccountSecret {
			return &BadSetting{k, fmt.Sprintf("expected 1 to %d characters", maxAccountSecret)}
		}
		into[k] = s
	}
	return nil
}
