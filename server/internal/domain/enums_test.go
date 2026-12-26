package domain

import "testing"

func TestEnumValidity(t *testing.T) {
	valid := []interface{ Valid() bool }{
		EnvDev, EnvStaging, EnvProdLocked,
		ProtocolREST, ProtocolGRPC, ProtocolWS,
		CredPool, CredBootstrapSignup, CredLogin,
		LoginPerUser, LoginShared,
		RunLocal, RunDistributed,
		RunPending, RunRunning, RunCompleted, RunKilled, RunFailed,
		FindingBreaks, FindingFails, FindingLimit,
	}
	for _, v := range valid {
		if !v.Valid() {
			t.Errorf("%v should be valid", v)
		}
	}

	invalid := []interface{ Valid() bool }{
		EnvClass("prod"), Protocol("tcp"), CredentialStrategy("oauth"),
		LoginScope("global"),
		RunMode("cluster"), RunStatus("paused"),
		FindingCategory("perf"),
	}
	for _, v := range invalid {
		if v.Valid() {
			t.Errorf("%v should be invalid", v)
		}
	}
}
