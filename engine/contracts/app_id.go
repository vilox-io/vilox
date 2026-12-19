package contracts

func AppID(apps map[string]string, platform, kind string) string {
	if app := apps[platform+":"+kind]; app != "" {
		return app
	}
	return apps[platform]
}

// ApplicationTargets resolves a logical application ID to its declared
// platform package mapping. Additional applications are checked before the
// primary application. Only a declared logical ID matches: a raw package
// name never resolves, because treating it as a logical ID would let a case
// or session widen its target beyond what the workspace declared.
func ApplicationTargets(applications []Application, primaryAppID string, primaryTargets map[string]string, appID string) (map[string]string, bool) {
	if appID == "" {
		return nil, false
	}
	for _, application := range applications {
		if application.ID == appID {
			return application.Targets, true
		}
	}
	if primaryAppID == appID {
		return primaryTargets, true
	}
	return nil, false
}
