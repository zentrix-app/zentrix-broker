package main

import (
	"html"
	"html/template"
	"regexp"
	"strings"
	"time"
)

// loginEmailHTML uses tables and inline styles only: Gmail and Outlook drop most other CSS.
const loginEmailHTML = `<!doctype html>
<html lang="vi"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light"><meta name="supported-color-schemes" content="light"><title>{{.Title}}</title></head>
<body style="margin:0;padding:0;background-color:#f3f5f6;-webkit-text-size-adjust:100%">
<div style="display:none;max-height:0;overflow:hidden;opacity:0;color:#f3f5f6">Mã hết hạn lúc {{.Expires}}. Không đưa mã này cho bất kỳ ai.</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#f3f5f6" style="background-color:#f3f5f6"><tr><td align="center" style="padding:40px 12px">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width:520px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#0a1117">
<tr><td style="padding:0 4px 20px"><table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>
<td style="padding-right:10px"><img src="https://app.zentrix.cash/assets/icons/icon-192x192.png" width="32" height="32" alt="" style="display:block;border:0;border-radius:8px"></td>
<td style="font-size:18px;line-height:32px;font-weight:700;color:#0a1117">Zentrix</td></tr></table></td></tr>
<tr><td bgcolor="#ffffff" style="background-color:#ffffff;border:1px solid #e1e6e9;border-radius:16px;padding:36px 28px">
<h1 style="margin:0 0 10px;font-size:24px;line-height:32px;font-weight:700;color:#0a1117">{{.Title}}</h1>
{{range .Body}}<p style="margin:0 0 12px;font-size:15px;line-height:24px;color:#475467;word-break:break-word">{{.}}</p>
{{end}}<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin-top:16px"><tr><td align="center" bgcolor="#0a1117" style="background-color:#0a1117;border-radius:12px;padding:28px 4px 28px 14px;font-family:'SF Mono',Menlo,Consolas,'Courier New',monospace;font-size:38px;line-height:46px;font-weight:700;letter-spacing:10px;color:#00ff7f">{{.Code}}</td></tr></table>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin-top:24px;font-size:14px;line-height:20px">
<tr><td style="padding:11px 12px 11px 0;border-bottom:1px solid #edf0f2;color:#5b6876;white-space:nowrap">Tài khoản</td><td align="right" style="padding:11px 0;border-bottom:1px solid #edf0f2;font-weight:600;color:#0a1117;word-break:break-word">{{.Email}}</td></tr>
<tr><td style="padding:11px 12px 11px 0;border-bottom:1px solid #edf0f2;color:#5b6876;white-space:nowrap">Thiết bị</td><td align="right" style="padding:11px 0;border-bottom:1px solid #edf0f2;font-weight:600;color:#0a1117;word-break:break-word">{{.Device}}</td></tr>
<tr><td style="padding:11px 12px 11px 0;border-bottom:1px solid #edf0f2;color:#5b6876;white-space:nowrap">Địa chỉ IP</td><td align="right" style="padding:11px 0;border-bottom:1px solid #edf0f2;font-weight:600;color:#0a1117;word-break:break-word">{{.IP}}</td></tr>
<tr><td style="padding:11px 12px 11px 0;border-bottom:1px solid #edf0f2;color:#5b6876;white-space:nowrap">Yêu cầu lúc</td><td align="right" style="padding:11px 0;border-bottom:1px solid #edf0f2;font-weight:600;color:#0a1117">{{.Requested}}</td></tr>
<tr><td style="padding:11px 12px 11px 0;color:#5b6876;white-space:nowrap">Hết hạn lúc</td><td align="right" style="padding:11px 0;font-weight:600;color:#0a1117">{{.Expires}}</td></tr></table>
{{if .Note}}<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin-top:20px"><tr><td bgcolor="#f6f8f9" style="background-color:#f6f8f9;border-radius:10px;padding:16px 18px;font-size:13px;line-height:21px;color:#475467">{{.Note}}</td></tr></table>
{{end}}</td></tr>
<tr><td align="center" style="padding:24px 16px 0;font-size:12px;line-height:19px;color:#5b6876">Email tự động, vui lòng không trả lời.<br><a href="https://app.zentrix.cash" style="color:#5b6876;text-decoration:underline">app.zentrix.cash</a></td></tr>
</table></td></tr></table></body></html>`

var (
	loginEmailTemplate = template.Must(template.New("login-email").Parse(loginEmailHTML))
	vietnamTime        = time.FixedZone("GMT+7", 7*60*60)
	placeholderRE      = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_]+)\s*\}\}`)
)

const emailTimeLayout = "15:04, 02/01/2006"

// defaultLoginContent is used until an admin edits the text; keep it equal to LOGIN_CODE in zentrix-backend-go.
var defaultLoginContent = emailContent{
	Subject: "Mã đăng nhập Zentrix: {{code}}",
	Title:   "Xác nhận đăng nhập",
	Body:    "Nhập mã dưới đây để đăng nhập vào Zentrix.",
	Note:    "Không phải bạn? Hãy bỏ qua email này, không ai đăng nhập được nếu thiếu mã. Zentrix không bao giờ hỏi mã của bạn qua điện thoại, tin nhắn hay email.",
}

// renderedMail is a ready email; logSubject has the code masked.
type renderedMail struct{ subject, logSubject, html, text string }

// fillText replaces placeholders in one pass, so values are never read as placeholders.
func fillText(s string, values map[string]string) string {
	return placeholderRE.ReplaceAllStringFunc(s, func(p string) string { return values[placeholderRE.FindStringSubmatch(p)[1]] })
}

// renderLoginEmail builds a sign-in code email; content is nil for the default text.
func renderLoginEmail(m loginMail, content *emailContent) renderedMail {
	if content == nil {
		content = &defaultLoginContent
	}
	at := m.requested.In(vietnamTime)
	values := map[string]string{
		"code": m.code, "email": m.to, "device": m.device, "ip": m.ip,
		"requested_at": at.Format(emailTimeLayout), "expires_at": at.Add(loginCodeTTL).Format(emailTimeLayout),
	}
	title, note := fillText(content.Title, values), fillText(content.Note, values)
	var body []string
	for _, p := range strings.Split(fillText(content.Body, values), "\n") {
		if p = strings.TrimSpace(p); p != "" {
			body = append(body, p)
		}
	}

	var page strings.Builder
	// Writing to a strings.Builder cannot fail and the template is checked at start.
	_ = loginEmailTemplate.Execute(&page, map[string]any{
		"Title": title, "Body": body, "Note": note, "Code": m.code, "Device": m.device, "IP": m.ip,
		// Long addresses wrap before the @ on phones.
		"Email":     template.HTML(strings.Replace(html.EscapeString(m.to), "@", "<wbr>@", 1)),
		"Requested": values["requested_at"], "Expires": values["expires_at"],
	})
	text := []string{title, strings.Join(body, "\n"), "Mã đăng nhập: " + m.code,
		"Tài khoản: " + m.to + "\nThiết bị: " + m.device + "\nĐịa chỉ IP: " + m.ip +
			"\nYêu cầu lúc: " + values["requested_at"] + "\nHết hạn lúc: " + values["expires_at"], note}

	out := renderedMail{html: page.String(), text: strings.TrimSpace(strings.Join(text, "\n\n"))}
	out.subject = strings.Join(strings.Fields(fillText(content.Subject, values)), " ")
	values["code"] = maskedCode
	out.logSubject = strings.Join(strings.Fields(fillText(content.Subject, values)), " ")
	return out
}
