package contracts

func AppID(apps map[string]string, platform, kind string) string {
	if app := apps[platform+":"+kind]; app != "" {
		return app
	}
	return apps[platform]
}
