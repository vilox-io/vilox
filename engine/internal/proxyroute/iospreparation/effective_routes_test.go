package iospreparation

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestScopedReadbackUsesActualPrimaryRoute(t *testing.T) {
	cases := []struct {
		name string
		ok   bool
	}{
		{"standard_mac_scoped", true}, {"unselected_scope_preserved", true},
		{"actual_interface_differs_from_configured_bsd", true}, {"both_families_one_service", true},
		{"selected_scope_missing", false}, {"only_unrelated_scope_matches", false},
		{"selected_scope_wrong_endpoint", false}, {"root_wrong_endpoint", false},
		{"scope_pac_enabled", false}, {"scope_bypass", false},
		{"global_supplemental", false}, {"scoped_supplemental", false},
		{"app_service_override", false}, {"domain_override", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, p, req := fixture(t)
			if tc.name == "actual_interface_differs_from_configured_bsd" {
				p.s.Services[0].Interface = "configured-parent"
			}
			if tc.name == "both_families_one_service" {
				p.s.PrimaryRoutes = append(p.s.PrimaryRoutes, PrimaryRoute{Family: "IPv6", ServiceID: "service-uuid", Interface: "en0"})
			}
			var neighbor json.RawMessage
			if tc.name == "unselected_scope_preserved" {
				var original map[string]json.RawMessage
				_ = json.Unmarshal(p.s.EffectiveProxies, &original)
				var scopes map[string]json.RawMessage
				_ = json.Unmarshal(original["__SCOPED__"], &scopes)
				neighbor = json.RawMessage(`{"HTTPEnable":1,"HTTPProxy":"unrelated-owner","HTTPPort":7897}`)
				scopes["en9"] = neighbor
				original["__SCOPED__"], _ = json.Marshal(scopes)
				p.s.EffectiveProxies, _ = json.Marshal(original)
			}
			r := plan(t, m, req)
			p.after = func() error {
				var effective map[string]json.RawMessage
				_ = json.Unmarshal(p.s.EffectiveProxies, &effective)
				var scoped map[string]json.RawMessage
				_ = json.Unmarshal(effective["__SCOPED__"], &scoped)
				var policy map[string]json.RawMessage
				_ = json.Unmarshal(scoped["en0"], &policy)
				switch tc.name {
				case "selected_scope_missing":
					delete(scoped, "en0")
				case "only_unrelated_scope_matches":
					scoped["en9"] = scoped["en0"]
					delete(scoped, "en0")
				case "selected_scope_wrong_endpoint":
					policy["HTTPPort"] = json.RawMessage(`7897`)
				case "root_wrong_endpoint":
					effective["HTTPSPort"] = json.RawMessage(`7897`)
				case "scope_pac_enabled":
					policy["ProxyAutoConfigEnable"] = json.RawMessage(`1`)
				case "scope_bypass":
					policy["ExceptionsList"] = json.RawMessage(`["*.ordinary.invalid"]`)
				case "global_supplemental":
					effective["__SUPPLEMENTAL__"] = json.RawMessage(`[{"__MATCH_DOMAIN__":"ordinary.invalid"}]`)
				case "scoped_supplemental":
					policy["__SUPPLEMENTAL__"] = json.RawMessage(`[{"__MATCH_DOMAIN__":"ordinary.invalid"}]`)
				case "app_service_override":
					effective["__SERVICES__"] = json.RawMessage(`{"app-service":{"HTTPEnable":0}}`)
				case "domain_override":
					policy["SupplementalMatchDomains"] = json.RawMessage(`["ordinary.invalid"]`)
				}
				if _, ok := scoped["en0"]; ok {
					scoped["en0"], _ = json.Marshal(policy)
				}
				effective["__SCOPED__"], _ = json.Marshal(scoped)
				p.s.EffectiveProxies, _ = json.Marshal(effective)
				return nil
			}
			out, err := m.Apply(ctx, r.Plan.ID, auth(r))
			if p.writes != 1 || out.ProxyVerified != tc.ok || (err == nil) != tc.ok || out.TrustVerified || out.AppTLSVerified {
				t.Fatalf("state=%s code=%s proxyVerified=%v writes=%d err=%v", out.State, out.ErrorCode, out.ProxyVerified, p.writes, err)
			}
			if !tc.ok && out.State != "unresolved" {
				t.Fatal("unproved route was not retained", out)
			}
			if neighbor != nil {
				var effective map[string]json.RawMessage
				_ = json.Unmarshal(p.s.EffectiveProxies, &effective)
				var scoped map[string]json.RawMessage
				_ = json.Unmarshal(effective["__SCOPED__"], &scoped)
				if !equalJSON(neighbor, scoped["en9"]) {
					t.Fatal("unselected scoped service changed")
				}
			}
		})
	}
}

func TestPrimaryRouteFactsRequiredBeforeDispatch(t *testing.T) {
	for _, name := range []string{"missing_routes", "missing_interface", "duplicate_family", "wrong_index", "unknown_service", "non_primary_service"} {
		t.Run(name, func(t *testing.T) {
			m, p, req := fixture(t)
			switch name {
			case "missing_routes":
				p.s.PrimaryRoutes = nil
			case "missing_interface":
				p.s.PrimaryRoutes[0].Interface = ""
			case "duplicate_family":
				p.s.PrimaryRoutes = append(p.s.PrimaryRoutes, p.s.PrimaryRoutes[0])
			case "wrong_index":
				p.s.PrimaryServices = []string{"different-service"}
			case "unknown_service":
				p.s.PrimaryRoutes[0].ServiceID = "missing-service"
			case "non_primary_service":
				extra := clone(p.s.Services[0])
				extra.ID = "extra-service"
				extra.Interface = "en9"
				p.s.Services = append(p.s.Services, extra)
				req.ServiceIDs = append(req.ServiceIDs, extra.ID)
			}
			if _, err := m.Plan(ctx, req); !errors.Is(err, ErrInvalid) || p.writes != 0 {
				t.Fatal("incomplete route accepted", err)
			}
		})
	}
}

func TestPublishedBindingHashRejectsRehashedForgery(t *testing.T) {
	m, p, req := fixture(t)
	r := plan(t, m, req)
	if r.Plan.BindingHash == "" || r.Plan.BindingHash != BindingHash(r.Plan.Binding) {
		t.Fatal("binding hash is not published from actual binding")
	}
	path := journalPath(m.root, p.s.HostID)
	j, e := readJournal(path)
	if e != nil {
		t.Fatal(e)
	}
	forged := j.Records[r.Plan.ID]
	forged.Plan.BindingHash = "counterfeit"
	forged.Plan.Hash = PlanHash(forged.Plan)
	j.Records[r.Plan.ID] = forged
	if e = saveJournal(path, j); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Get(ctx, r.Plan.ID); !errors.Is(e, ErrInvalid) || p.writes != 0 {
		t.Fatal("rehashed forged owner was accepted", e)
	}
}
