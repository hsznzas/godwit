package app

import (
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/theme"
)

// settingsMark is the icon of a settings page or section and its color, one
// of theme.LabelNames.
type settingsMark struct{ icon, color string }

// draw draws the mark at size: filled where fill is set and the icon has a
// fill style.
func (m settingsMark) draw(size float32, fill bool) {
	svg := icons.Get(m.icon)
	if fill {
		svg = icons.FillOr(m.icon)
	}
	ui.Icon(svg).Style(style.Width(size), style.Height(size), style.NoShrink(true), style.TextColor(theme.Of().Label(m.color).Text))
}

// accountPageMark is the mark of an account's sections that have none of their own.
var accountPageMark = settingsMark{"user", "blue"}

// sectionMarks are the settings sections' marks by title (a catalog key). A
// section named as a page, as 重新识别 is of 安全, has the page's color.
var sectionMarks = map[string]settingsMark{
	// an account's page
	"settings.account.basic":           {"user", "blue"},
	"settings.account.mailbox":         {"inbox", "sky"},
	"settings.account.sync":            {"refresh-cw", "emerald"},
	"settings.account.login":           {"label-key-2", "amber"},
	"settings.account.export":          {"download", "teal"},
	"settings.account.remove":          {"trash-2", "red"},
	"settings.account.archive.storage": {"archive", "orange"},
	"settings.account.signature":       {"quill-pen", "fuchsia"},
	"settings.account.ai":              {"sparkles", "violet"},
	"settings.account.mcp":             {"component", "cyan"},
	"settings.addressbooks":            {"contacts", "green"},
	"settings.identity":                {"at", "indigo"},
	"settings.devicesync":              {"monitor", "teal"},
	"settings.applerelay":              {"eye-off", "indigo"},
	// 通用
	"settings.appearance":    {"label-palette", "pink"},
	"settings.language":      {"languages", "indigo"},
	"settings.startup":       {"play", "green"},
	"mail.unified.inbox":     {"inbox", "sky"},
	"settings.notifications": {"label-notification-3", "amber"},
	"settings.mail":          {"mail", "sky"},
	"settings.proxy":         {"globe", "cyan"},
	// 签名, 标签, 规则
	"settings.signatures.options": {"sliders-horizontal", "fuchsia"},
	"settings.signature.content":  {"pen-line", "violet"},
	"settings.signature.default":  {"check", "green"},
	"settings.signature.delete":   {"trash-2", "red"},
	"settings.labels.list":        {"tag", "orange"},
	"settings.labels.display":     {"eye", "sky"},
	"settings.labels.auto":        {"wand-sparkles", "violet"},
	"settings.labels.rescan":      {"refresh-cw", "emerald"},
	"settings.rules.list":         {"filter", "teal"},
	"settings.rules.templates":    {"copy", "indigo"},
	"settings.rules.when":         {"filter", "teal"},
	"settings.rules.if":           {"filter", "teal"},
	"settings.rules.then":         {"play", "green"},
	"settings.rules.preview":      {"eye", "sky"},
	// 空间占用
	"settings.storage.mailboxes":   {"inbox", "sky"},
	"settings.storage.computer":    {"monitor", "indigo"},
	"settings.storage.cleanup":     {"trash-2", "red"},
	"settings.storage.usage":       {"pie-chart-2", "emerald"},
	"settings.storage.senders":     {"user", "blue"},
	"settings.storage.largest":     {"label-bar-chart-box", "orange"},
	"settings.storage.attachments": {"paperclip", "amber"},
	"settings.storage.folders":     {"folder", "yellow"},
	// 键盘快捷键
	"settings.shortcuts.list":    {"list", "sky"},
	"settings.shortcuts.sidebar": {"panel-left", "indigo"},
	"settings.shortcuts.message": {"mail-open", "emerald"},
	"settings.shortcuts.window":  {"monitor", "violet"},
	"settings.shortcuts.search":  {"search", "amber"},
	// AI 与扩展
	"settings.models.services":   {"brain-4", "violet"},
	"settings.models.usage":      {"sliders-horizontal", "blue"},
	"settings.models.files":      {"download", "teal"},
	"settings.ext.sec.skills":    {"file-pen", "pink"},
	"settings.ext.builtin":       {"puzzle", "lime"},
	"settings.ext.sec.installed": {"circle-check", "green"},
	"settings.ext.sec.add":       {"plus", "blue"},
	"settings.local_api":         {"code", "indigo"},
	"settings.local_api.connect": {"link", "cyan"},
	"settings.accounts":          {"user", "blue"},
	// 隐私与安全
	"settings.masking.custom":        {"pen-line", "orange"},
	"settings.masking.preview":       {"eye", "sky"},
	"settings.masking.log":           {"file-text", "indigo"},
	"settings.security.rescan":       {"shield-check", "green"},
	"settings.trusted":               {"circle-check", "emerald"},
	"settings.simplelogin.mailbox":   {"mail", "sky"},
	"settings.simplelogin.mailboxes": {"inbox", "blue"},
	"settings.simplelogin.aliases":   {"at", "violet"},
	"settings.network.godwit":        {"globe", "cyan"},
	"settings.network.avatars":       {"user", "pink"},
	"settings.network.elsewhere":     {"external-link", "orange"},
	// the view editor, which draws its sections as these pages do
	"view.editor.conditions": {"filter", "teal"},
	"view.editor.groups":     {"list", "sky"},
	"view.editor.templates":  {"copy", "indigo"},
	"view.editor.exceptions": {"circle-x", "red"},
}

// titleMarks are sectionMarks by title in the language shown, made anew as
// that changes; UI thread.
var titleMarks struct {
	lang  string
	marks map[string]settingsMark
}

// sectionMark is the mark of the section titled title (translated); one
// named by what it holds, as a day or a server, has its page's.
func sectionMark(title string) settingsMark {
	if lang := i18n.Language(); titleMarks.marks == nil || titleMarks.lang != lang {
		marks := make(map[string]settingsMark, len(sectionMarks))
		keys := make([]string, 0, len(sectionMarks))
		for key := range sectionMarks {
			keys = append(keys, key)
		}
		slices.Sort(keys) // two sections of one title keep the same mark each time
		for _, key := range keys {
			marks[i18n.T(key)] = sectionMarks[key]
		}
		marks["OpenPGP"] = settingsMark{"lock", "pink"} // the same in every language
		titleMarks.lang, titleMarks.marks = lang, marks
	}
	if m, ok := titleMarks.marks[title]; ok {
		return m
	}
	if settingsTOC != nil {
		return settingsTOC.mark
	}
	return accountPageMark
}
