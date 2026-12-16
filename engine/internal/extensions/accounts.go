package extensions

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const pluginAccountsKind = "plugin_accounts"

type pluginAccountsDocument struct {
	Accounts map[string]pluginAccountRecord `json:"accounts"`
	Bindings map[string]string              `json:"bindings"`
}

type pluginAccountRecord struct {
	Name   string            `json:"name"`
	Values map[string]string `json:"values"`
}

func validAccountID(id string) bool {
	return id != "" && id == strings.TrimSpace(id)
}

func (m Manager) declaredSettingsPlugin(ctx context.Context, workspaceID, id string) (Installed, error) {
	plugin, err := m.declaredPlugin(ctx, workspaceID, id)
	if err != nil {
		return Installed{}, err
	}
	if len(plugin.Settings) == 0 {
		return Installed{}, errors.New("PLUGIN_SETTINGS_NOT_DECLARED")
	}
	return plugin, nil
}

func (m Manager) readAccounts(ctx context.Context, pluginID string) (pluginAccountsDocument, int64, error) {
	if m.WorkspaceStore == nil {
		return pluginAccountsDocument{}, 0, errors.New("WORKSPACE_STORE_REQUIRED")
	}
	doc := pluginAccountsDocument{}
	revision, err := m.WorkspaceStore.Get(ctx, pluginAccountsKind, pluginID, &doc)
	if errors.Is(err, store.ErrNotFound) {
		return pluginAccountsDocument{
			Accounts: map[string]pluginAccountRecord{},
			Bindings: map[string]string{},
		}, 0, nil
	}
	if err != nil {
		return pluginAccountsDocument{}, 0, err
	}
	if doc.Accounts == nil {
		doc.Accounts = map[string]pluginAccountRecord{}
	}
	if doc.Bindings == nil {
		doc.Bindings = map[string]string{}
	}
	return doc, revision, nil
}

func (m Manager) saveAccounts(ctx context.Context, pluginID string, doc pluginAccountsDocument, revision int64) error {
	item := store.Doc{Kind: pluginAccountsKind, ID: pluginID, Value: doc}
	if revision == 0 {
		item.CreateOnly = true
	} else {
		item.Expected = &revision
	}
	err := m.WorkspaceStore.Batch(ctx, []store.Doc{item}, "plugin.accounts.changed", pluginID, nil)
	if errors.Is(err, store.ErrConflict) {
		return errors.New("PLUGIN_ACCOUNT_CONFLICT")
	}
	return err
}

// accountWorkspaces maps existing workspace IDs to workspace display names.
// Removed workspaces are absent so stale bindings never count as consumers.
func (m Manager) accountWorkspaces(ctx context.Context) (map[string]string, error) {
	rows, err := m.WorkspaceStore.List(ctx, "workspace", "")
	if err != nil {
		return nil, err
	}
	workspaces := make(map[string]string, len(rows))
	for _, raw := range rows {
		var workspace contracts.Workspace
		if err := contracts.DecodeJSON(raw, &workspace); err != nil {
			return nil, err
		}
		workspaces[workspace.WorkspaceID] = workspace.Name
	}
	return workspaces, nil
}

func accountWorkspaceNames(bindings map[string]string, workspaces map[string]string, accountID string) []string {
	workspaceNames := []string{}
	for workspaceID, bound := range bindings {
		if bound != accountID {
			continue
		}
		if name, exists := workspaces[workspaceID]; exists {
			workspaceNames = append(workspaceNames, name)
		}
	}
	sort.Strings(workspaceNames)
	return workspaceNames
}

func accountSettingValues(declared []Setting, stored map[string]string) []SettingValue {
	result := make([]SettingValue, 0, len(declared))
	for _, setting := range declared {
		value := stored[setting.Key]
		set := value != ""
		item := SettingValue{Key: setting.Key, Set: set}
		if set && !setting.Secret {
			item.Value = value
		}
		result = append(result, item)
	}
	return result
}

func accountContractValues(declared []Setting, stored map[string]string) []contracts.PluginSettingValue {
	settings := accountSettingValues(declared, stored)
	result := make([]contracts.PluginSettingValue, len(settings))
	for index, item := range settings {
		result[index] = contracts.PluginSettingValue{Key: item.Key, Set: item.Set, Value: item.Value}
	}
	return result
}

func (m Manager) workspaceAccount(ctx context.Context, pluginID, workspaceID string) (string, pluginAccountRecord, bool, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return "", pluginAccountRecord{}, false, errors.New("WORKSPACE_REQUIRED")
	}
	doc, _, err := m.readAccounts(ctx, pluginID)
	if err != nil {
		return "", pluginAccountRecord{}, false, err
	}
	accountID := doc.Bindings[workspaceID]
	if accountID == "" {
		return "", pluginAccountRecord{}, false, nil
	}
	record, exists := doc.Accounts[accountID]
	if !exists {
		return accountID, pluginAccountRecord{}, false, errors.New("PLUGIN_ACCOUNT_NOT_FOUND")
	}
	return accountID, record, true, nil
}

// Accounts lists globally stored accounts for one installed plugin using the
// plugin version selected by the workspace. The workspaceNames field contains
// display names only for workspaces that still exist, so stale bindings of
// removed workspaces are ignored.
func (m Manager) Accounts(ctx context.Context, workspaceID, pluginID string) ([]contracts.PluginAccount, error) {
	plugin, err := m.declaredSettingsPlugin(ctx, workspaceID, pluginID)
	if err != nil {
		return nil, err
	}
	doc, _, err := m.readAccounts(ctx, plugin.ID)
	if err != nil {
		return nil, err
	}
	workspaces, err := m.accountWorkspaces(ctx)
	if err != nil {
		return nil, err
	}
	accounts := make([]contracts.PluginAccount, 0, len(doc.Accounts))
	for accountID, record := range doc.Accounts {
		accounts = append(accounts, contracts.PluginAccount{
			AccountID:      accountID,
			PluginID:       plugin.ID,
			Name:           record.Name,
			Values:         accountContractValues(plugin.Settings, record.Values),
			WorkspaceNames: accountWorkspaceNames(doc.Bindings, workspaces, accountID),
		})
	}
	sort.Slice(accounts, func(i, j int) bool {
		if accounts[i].Name != accounts[j].Name {
			return accounts[i].Name < accounts[j].Name
		}
		return accounts[i].AccountID < accounts[j].AccountID
	})
	return accounts, nil
}

// SaveAccount creates an account when accountID is empty and updates an
// existing account otherwise. Omitted value keys are preserved and empty
// strings remove keys.
func (m Manager) SaveAccount(ctx context.Context, workspaceID, pluginID, accountID, name string, values map[string]string) (contracts.PluginAccount, error) {
	plugin, err := m.declaredSettingsPlugin(ctx, workspaceID, pluginID)
	if err != nil {
		return contracts.PluginAccount{}, err
	}
	declared := make(map[string]bool, len(plugin.Settings))
	for _, setting := range plugin.Settings {
		declared[setting.Key] = true
	}
	for key := range values {
		if !declared[key] {
			return contracts.PluginAccount{}, errors.New("PLUGIN_SETTING_UNKNOWN")
		}
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return contracts.PluginAccount{}, errors.New("PLUGIN_ACCOUNT_NAME_REQUIRED")
	}
	if accountID != "" && !validAccountID(accountID) {
		return contracts.PluginAccount{}, errors.New("PLUGIN_ACCOUNT_ID_INVALID")
	}
	workspaces, err := m.accountWorkspaces(ctx)
	if err != nil {
		return contracts.PluginAccount{}, err
	}
	doc, revision, err := m.readAccounts(ctx, plugin.ID)
	if err != nil {
		return contracts.PluginAccount{}, err
	}
	var record pluginAccountRecord
	if accountID == "" {
		accountID = store.ID("account")
	} else {
		var exists bool
		record, exists = doc.Accounts[accountID]
		if !exists {
			return contracts.PluginAccount{}, errors.New("PLUGIN_ACCOUNT_NOT_FOUND")
		}
	}
	merged := make(map[string]string, len(record.Values)+len(values))
	for key, value := range record.Values {
		merged[key] = value
	}
	for key, value := range values {
		if value == "" {
			delete(merged, key)
			continue
		}
		merged[key] = value
	}
	record.Name = name
	record.Values = merged
	doc.Accounts[accountID] = record
	if err := m.saveAccounts(ctx, plugin.ID, doc, revision); err != nil {
		return contracts.PluginAccount{}, err
	}
	return contracts.PluginAccount{
		AccountID:      accountID,
		PluginID:       plugin.ID,
		Name:           record.Name,
		Values:         accountContractValues(plugin.Settings, record.Values),
		WorkspaceNames: accountWorkspaceNames(doc.Bindings, workspaces, accountID),
	}, nil
}

// BindAccount selects an account for one workspace's plugin settings. An
// empty accountID unbinds and restores the workspace's private settings.
func (m Manager) BindAccount(ctx context.Context, workspaceID, pluginID, accountID string) (Settings, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return Settings{}, errors.New("WORKSPACE_REQUIRED")
	}
	plugin, err := m.declaredSettingsPlugin(ctx, workspaceID, pluginID)
	if err != nil {
		return Settings{}, err
	}
	if accountID != "" && !validAccountID(accountID) {
		return Settings{}, errors.New("PLUGIN_ACCOUNT_ID_INVALID")
	}
	doc, revision, err := m.readAccounts(ctx, plugin.ID)
	if err != nil {
		return Settings{}, err
	}
	if accountID == "" {
		stored, _, err := m.readSettings(ctx, workspaceID, plugin)
		if err != nil {
			return Settings{}, err
		}
		if _, bound := doc.Bindings[workspaceID]; bound {
			delete(doc.Bindings, workspaceID)
			if err := m.saveAccounts(ctx, plugin.ID, doc, revision); err != nil {
				return Settings{}, err
			}
		}
		return settingValues(plugin.Settings, stored), nil
	}
	record, exists := doc.Accounts[accountID]
	if !exists {
		return Settings{}, errors.New("PLUGIN_ACCOUNT_NOT_FOUND")
	}
	if doc.Bindings[workspaceID] != accountID {
		doc.Bindings[workspaceID] = accountID
		if err := m.saveAccounts(ctx, plugin.ID, doc, revision); err != nil {
			return Settings{}, err
		}
	}
	return Settings{
		AccountID: accountID,
		Values:    accountSettingValues(plugin.Settings, record.Values),
	}, nil
}

// RemoveAccount deletes an unused account. Bindings to workspaces that no
// longer exist do not block removal and are pruned with the account.
func (m Manager) RemoveAccount(ctx context.Context, workspaceID, pluginID, accountID string) error {
	plugin, err := m.declaredSettingsPlugin(ctx, workspaceID, pluginID)
	if err != nil {
		return err
	}
	if !validAccountID(accountID) {
		return errors.New("PLUGIN_ACCOUNT_ID_INVALID")
	}
	doc, revision, err := m.readAccounts(ctx, plugin.ID)
	if err != nil {
		return err
	}
	if _, exists := doc.Accounts[accountID]; !exists {
		return errors.New("PLUGIN_ACCOUNT_NOT_FOUND")
	}
	workspaces, err := m.accountWorkspaces(ctx)
	if err != nil {
		return err
	}
	for workspaceID, bound := range doc.Bindings {
		if bound != accountID {
			continue
		}
		name, exists := workspaces[workspaceID]
		if !exists {
			continue
		}
		if name == "" {
			name = workspaceID
		}
		return fmt.Errorf("PLUGIN_ACCOUNT_IN_USE: %s is bound to %s", accountID, name)
	}
	delete(doc.Accounts, accountID)
	for workspaceID, bound := range doc.Bindings {
		if bound == accountID {
			delete(doc.Bindings, workspaceID)
			continue
		}
		if _, exists := workspaces[workspaceID]; !exists {
			delete(doc.Bindings, workspaceID)
		}
	}
	return m.saveAccounts(ctx, plugin.ID, doc, revision)
}
