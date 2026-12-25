package apiproviders

import (
	"strings"
	"testing"
)

func TestDefaultProviderConfigurationIsCompatibleAndOrdered(t *testing.T) {
	settings, err := FromValues(map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(settings.Order, ","), DefaultOrder; got != want {
		t.Fatalf("provider order = %q, want %q", got, want)
	}
	if got, want := strings.Join(settings.Enabled, ","), DefaultEnabled; got != want {
		t.Fatalf("enabled providers = %q, want %q", got, want)
	}
	if got := strings.Join(settings.OrderedEnabled(), ","); got != "codal_search,tsetmc_prepared_symbol,tsetmc_prepared_global" {
		t.Fatalf("ordered enabled providers = %q", got)
	}
}

func TestBrsAPIRequiresKeyAndAcceptsOnlySafeKeyCharacters(t *testing.T) {
	settings := Settings{
		Order:         AllCodalProviders,
		Enabled:       []string{BrsAPICodal},
		PagesPerCycle: DefaultPages,
	}
	if _, err := Validate(settings); err == nil {
		t.Fatal("BrsApi enabled without an API key was accepted")
	}
	settings.BrsAPIKey = "local-key_123456"
	if got, err := Validate(settings); err != nil || got.BrsAPIKey != settings.BrsAPIKey {
		t.Fatalf("valid BrsApi key rejected: %#v %v", got, err)
	}
	for _, bad := range []string{"bad key", "key#part", "key'part", "key\\part", "key\npart"} {
		settings.BrsAPIKey = bad
		if _, err := Validate(settings); err == nil {
			t.Fatalf("invalid API key %q was accepted", bad)
		}
	}
}

func TestProviderListsRejectDuplicatesUnknownIDsAndEmptyEnabledSet(t *testing.T) {
	tests := []struct {
		name     string
		settings Settings
	}{
		{
			name: "duplicate order",
			settings: Settings{
				Order:         []string{BrsAPICodal, BrsAPICodal, TSETMCPreparedSymbol, TSETMCPreparedGlobal},
				Enabled:       []string{TSETMCPreparedSymbol},
				PagesPerCycle: DefaultPages,
			},
		},
		{
			name: "unknown provider",
			settings: Settings{
				Order:         []string{BrsAPICodal, CodalSearch, TSETMCPreparedSymbol, TSETMCPreparedGlobal},
				Enabled:       []string{"made_up"},
				PagesPerCycle: DefaultPages,
			},
		},
		{
			name: "empty enabled",
			settings: Settings{
				Order:         AllCodalProviders,
				Enabled:       []string{},
				PagesPerCycle: DefaultPages,
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := Validate(test.settings); err == nil {
				t.Fatal("invalid provider settings were accepted")
			}
		})
	}
}

func TestProviderPageBudgetIsBounded(t *testing.T) {
	settings := Settings{
		Order:         AllCodalProviders,
		Enabled:       []string{TSETMCPreparedSymbol},
		PagesPerCycle: 101,
	}
	if _, err := Validate(settings); err == nil {
		t.Fatal("page budget above 100 was accepted")
	}
	settings.PagesPerCycle = 1
	if _, err := Validate(settings); err == nil {
		t.Fatal("page budget below 2 was accepted")
	}
}
