package dsmfake

// Support access: fast support (SYNO.SupportService.Setting, whose provider
// calls use version 1), the remote support channel (SYNO.Core.SupportForm.Service)
// and device analytics (SYNO.Core.DataCollect). Everything starts off, as on
// the test DSM.

func init() {
	addSettingsGroup("SYNO.SupportService.Setting", map[string]any{"fast_support": false}, "fast_support")
	addSettingsGroup("SYNO.Core.SupportForm.Service", map[string]any{
		"app_list": []any{
			map[string]any{"enable": false, "id": "performance", "name": "Performance"},
		},
		"enable_support_channel":  false,
		"expiredate":              nil,
		"fan_debug_en":            false,
		"fan_num":                 4.0,
		"hibernation_debug_en":    false,
		"hibernation_debug_level": 0.0,
		"log_level_up":            false,
		"sns_identifier_key":      nil,
		"sysstat_dump_en":         false,
	}, "enable_support_channel")
	addSettingsGroup("SYNO.Core.DataCollect", map[string]any{"enable": false}, "enable")

	apis := map[string]API{
		"SYNO.SupportService.Setting":   {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.Core.SupportForm.Service": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.DataCollect":         {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}

	register(apis, settingsHandler(apis))
}
