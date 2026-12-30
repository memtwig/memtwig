package cloud

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
	"time"
)

// Transactional magic-link email (sign-in / signup confirmation).
//
// Visual language follows the warm-paper identity (Tokens.swift, cloud/web
// SignIn, auth_pages.go): a crisp white rounded card sitting on the #f6f3ec
// warm-paper canvas, kept calm and airy:
//   - a quiet brand lockup (navy Atlas mark + "Orbit Atlas" wordmark + amber "Cloud")
//     on the paper above the card;
//   - the card is topped by a warm sunlit ambient hero (/email-hero.png): the 3D
//     mascot and its companion mini-bot, melting into pure #ffffff at the
//     bottom edge so hero and card body join with zero seam;
//   - a calm heading, one sentence naming the recipient, a #1b2636 navy CTA, a
//     two-line expiry/ignore note and the plain fallback link, without pills,
//     eyebrows or boxed strips;
//   - a quiet getorbit.dev/atlas and Privacy footer on the paper below the card.
//
// Rendering rules, chosen for real inbox compatibility (Apple Mail, Gmail web/app,
// Outlook desktop/web, Mailbox.org, Fastmail):
//   - table layout + inline CSS only; the <style> block is progressive enhancement
//     (mobile sizing, hover, dark mode) and nothing breaks when a client strips it;
//   - explicit bgcolor fallbacks on every surface so Outlook (no CSS gradients or
//     rounded corners) still renders crisp paper and a solid navy button;
//   - Outlook desktop gets a VML roundrect CTA; everyone else a real <a> button;
//   - all copy is live HTML text, never baked into images: with images blocked the
//     hero simply collapses (alt="") and the mark degrades to a plain navy tile;
//   - dark mode: color-scheme "light dark" plus a prefers-color-scheme block for
//     clients that honour it (Apple Mail, Outlook for Mac): the canvas turns deep
//     midnight and the lockup and footer flip to paper, while the card stays a
//     crisp white sheet so the hero keeps melting into it with no seam;
//   - no <svg> (Gmail strips it): both images are PNGs served publicly
//     (/email-hero.png, /email-mark.png);
//   - every dynamic value goes through html/template contextual escaping (the VML
//     button is rendered by its own html/template, then wrapped in mso comments).

// magicLinkEmail is the rendered message handed to the mail provider.
type magicLinkEmail struct {
	Subject string
	HTML    string
	Text    string
}

type magicLinkEmailData struct {
	Preheader string
	MarkURL   string
	HeroURL   string
	Heading   string
	LeadPre   string
	Email     string
	LeadPost  string
	CTA       string
	Link      string
	Minutes   int
	// MsoOpen/MsoClose are trusted constants (Outlook ghost table that caps width at
	// 520px); html/template would otherwise strip conditional comments.
	MsoOpen  template.HTML
	MsoClose template.HTML
	// MsoButton is the Outlook-only VML roundrect CTA, rendered through
	// magicLinkVML (so Link is escaped exactly like every other href) and wrapped in
	// <!--[if mso]> comments. NotMsoOpen/NotMsoClose hide the HTML button from Outlook.
	MsoButton   template.HTML
	NotMsoOpen  template.HTML
	NotMsoClose template.HTML
}

const (
	msoGhostOpen  = `<!--[if mso]><table role="presentation" width="520" align="center" cellpadding="0" cellspacing="0" border="0"><tr><td><![endif]-->`
	msoGhostClose = `<!--[if mso]></td></tr></table><![endif]-->`
	notMsoOpen    = `<!--[if !mso]><!-->`
	notMsoClose   = `<!--<![endif]-->`
)

// magicLinkVML renders the Outlook desktop button. Kept separate so html/template
// escapes .Link in URL context before the markup is wrapped in conditional comments.
var magicLinkVML = template.Must(template.New("magic-link-vml").Parse(`<v:roundrect xmlns:v="urn:schemas-microsoft-com:vml" xmlns:w="urn:schemas-microsoft-com:office:word" href="{{.Link}}" style="height:50px;v-text-anchor:middle;width:280px;" arcsize="24%" stroke="f" fillcolor="#1b2636"><w:anchorlock/><center style="color:#f6f3ec;font-family:'Segoe UI',Arial,sans-serif;font-size:15px;font-weight:600;">{{.CTA}}</center></v:roundrect>`))

// renderMagicLinkEmail builds subject, HTML and plain-text bodies for a magic link.
// purpose "signup" renders the confirmation variant; anything else is a sign-in.
func renderMagicLinkEmail(email, linkURL, purpose string) (magicLinkEmail, error) {
	minutes := int(DefaultMagicLinkTTL / time.Minute)
	d := magicLinkEmailData{
		Email:       email,
		Link:        linkURL,
		Minutes:     minutes,
		MarkURL:     emailMarkURL,
		HeroURL:     emailHeroURL,
		MsoOpen:     template.HTML(msoGhostOpen),
		MsoClose:    template.HTML(msoGhostClose),
		NotMsoOpen:  template.HTML(notMsoOpen),
		NotMsoClose: template.HTML(notMsoClose),
	}
	subject := "Sign in to Orbit Atlas"
	if purpose == "signup" {
		subject = "Confirm your email for Orbit Atlas"
		d.Heading = "Confirm your email"
		d.Preheader = fmt.Sprintf("One click to finish setting up Orbit Atlas. The link expires in %d minutes.", minutes)
		d.LeadPre = "Confirm "
		d.LeadPost = " to finish setting up your Orbit Atlas account."
		d.CTA = "Confirm email"
	} else {
		d.Heading = "Sign in to Orbit Atlas"
		d.Preheader = fmt.Sprintf("Your one-time sign-in link. It expires in %d minutes.", minutes)
		d.LeadPre = "Use the button below to sign in as "
		d.LeadPost = "."
		d.CTA = "Sign in to Orbit Atlas"
	}

	var vml bytes.Buffer
	if err := magicLinkVML.Execute(&vml, d); err != nil {
		return magicLinkEmail{}, err
	}
	d.MsoButton = template.HTML("<!--[if mso]>" + vml.String() + "<![endif]-->")

	var buf bytes.Buffer
	if err := magicLinkHTML.Execute(&buf, d); err != nil {
		return magicLinkEmail{}, err
	}

	var text strings.Builder
	text.WriteString(d.Heading + "\n\n")
	text.WriteString(d.LeadPre + email + d.LeadPost + "\n\n")
	text.WriteString(d.CTA + ":\n")
	text.WriteString(linkURL + "\n\n")
	fmt.Fprintf(&text, "This link expires in %d minutes and works once.\n", minutes)
	text.WriteString("Didn't request it? You can safely ignore this email.\n\n")
	text.WriteString("Orbit Atlas · getorbit.dev/atlas\n")

	return magicLinkEmail{Subject: subject, HTML: buf.String(), Text: text.String()}, nil
}

var magicLinkHTML = template.Must(template.New("magic-link").Parse(`<!DOCTYPE html>
<html lang="en" xmlns:v="urn:schemas-microsoft-com:vml" xmlns:o="urn:schemas-microsoft-com:office:office">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="x-apple-disable-message-reformatting">
<meta name="format-detection" content="telephone=no, date=no, address=no, email=no, url=no">
<meta name="color-scheme" content="light dark">
<meta name="supported-color-schemes" content="light dark">
<title>{{.Heading}}</title>
<!--[if mso]><noscript><xml><o:OfficeDocumentSettings><o:PixelsPerInch>96</o:PixelsPerInch></o:OfficeDocumentSettings></xml></noscript><![endif]-->
<style>
:root{color-scheme:light dark;supported-color-schemes:light dark}
body{margin:0;padding:0;width:100%;background-color:#f6f3ec;-webkit-text-size-adjust:100%;-ms-text-size-adjust:100%}
a.mt-cta:hover{background-color:#26354c !important}
a.mt-link:hover{color:#1b2636 !important}
@media (max-width:600px){
  .mt-outer{padding:28px 14px 36px !important}
  .mt-body{padding:2px 22px 30px !important}
  .mt-h1{font-size:24px !important;line-height:30px !important}
  .mt-lead{font-size:15px !important;line-height:24px !important}
  .mt-cta{display:block !important;width:auto !important}
  .mt-cta-wrap{width:100% !important}
}
@media (prefers-color-scheme:dark){
  body,.mt-canvas{background-color:#111419 !important;background-image:none !important}
  .mt-brand{color:#f6f3ec !important}
  .mt-amber{color:#e8a962 !important}
  .mt-foot,.mt-foot a{color:#8c95a2 !important}
  .mt-card{background-color:#ffffff !important;border-color:#2a303b !important}
}
</style>
</head>
<body class="mt-canvas" bgcolor="#f6f3ec" style="margin:0;padding:0;background-color:#f6f3ec;">
<div style="display:none;max-height:0;max-width:0;overflow:hidden;opacity:0;mso-hide:all;font-size:1px;line-height:1px;color:#f6f3ec;">{{.Preheader}}&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;</div>
<table class="mt-canvas" role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#f6f3ec" style="background-color:#f6f3ec;">
<tr>
<td class="mt-outer" align="center" style="padding:40px 20px 48px;">
{{.MsoOpen}}
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="width:100%;max-width:520px;">

<tr>
<td align="center" style="padding:0 0 22px;">
<table role="presentation" align="center" cellpadding="0" cellspacing="0" border="0" style="margin:0 auto;">
<tr>
<td width="28" height="28" bgcolor="#1b2636" valign="middle" style="width:28px;height:28px;background-color:#1b2636;border-radius:8px;font-size:0;line-height:0;"><img src="{{.MarkURL}}" width="28" height="28" alt="Orbit Atlas" style="display:block;border:0;border-radius:8px;width:28px;height:28px;outline:none;text-decoration:none;" /></td>
<td class="mt-brand" valign="middle" style="padding-left:10px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:17px;line-height:28px;font-weight:600;letter-spacing:-0.02em;color:#1b2636;white-space:nowrap;">Orbit Atlas</td>
<td class="mt-amber" valign="middle" style="padding-left:7px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:17px;line-height:28px;font-weight:400;letter-spacing:-0.02em;color:#8f5212;white-space:nowrap;">Cloud</td>
</tr>
</table>
</td>
</tr>

<tr>
<td align="center" style="padding:0;">
<table class="mt-card" role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#ffffff" style="width:100%;background-color:#ffffff;border:1px solid #ebe5d9;border-radius:24px;border-collapse:separate;overflow:hidden;">

<tr>
<td class="mt-hero" align="center" bgcolor="#ffffff" style="padding:0;background-color:#ffffff;border-radius:24px 24px 0 0;font-size:0;line-height:0;">
<img class="mt-hero-img" src="{{.HeroURL}}" width="520" height="230" alt="" style="display:block;margin:0 auto;border:0;outline:none;text-decoration:none;width:100%;max-width:520px;height:auto;border-radius:24px 24px 0 0;" />
</td>
</tr>

<tr>
<td class="mt-body" align="center" bgcolor="#ffffff" style="padding:2px 40px 34px;background-color:#ffffff;border-radius:0 0 24px 24px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;">
<h1 class="mt-h1" style="margin:0;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:27px;line-height:33px;font-weight:600;letter-spacing:-0.03em;color:#1b2636;">{{.Heading}}</h1>
<p class="mt-lead" style="margin:12px auto 0;max-width:400px;font-size:15.5px;line-height:25px;color:#4b5869;">{{.LeadPre}}<span style="color:#1b2636;font-weight:600;word-break:break-all;">{{.Email}}</span>{{.LeadPost}}</p>

<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin:28px 0 0;">
<tr>
<td align="center">
{{.MsoButton}}
{{.NotMsoOpen}}<table class="mt-cta-wrap" role="presentation" align="center" cellpadding="0" cellspacing="0" border="0" style="margin:0 auto;">
<tr>
<td align="center" bgcolor="#1b2636" class="mt-cta-wrap" style="background-color:#1b2636;border-radius:12px;">
<a class="mt-cta" href="{{.Link}}" target="_blank" rel="noopener" style="display:inline-block;padding:15px 34px;border-radius:12px;background-color:#1b2636;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:15px;line-height:20px;font-weight:600;letter-spacing:-0.01em;color:#f6f3ec;text-align:center;text-decoration:none;mso-padding-alt:0;">{{.CTA}}</a>
</td>
</tr>
</table>{{.NotMsoClose}}
</td>
</tr>
</table>

<p style="margin:24px 0 0;font-size:13px;line-height:21px;color:#6b7788;">This link expires in {{.Minutes}} minutes and works once.<br>Didn't request it? You can safely ignore this email.</p>

<p style="margin:26px 0 0;font-size:12px;line-height:19px;color:#6b7788;">Button not working? Paste this link into your browser.<br>
<a class="mt-link" href="{{.Link}}" target="_blank" rel="noopener" style="color:#6b7788;text-decoration:none;word-break:break-all;overflow-wrap:anywhere;font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,'Liberation Mono',monospace;font-size:11.5px;">{{.Link}}</a></p>
</td>
</tr>

</table>
</td>
</tr>

<tr>
<td class="mt-foot" align="center" style="padding:24px 0 0;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:12px;line-height:18px;color:#6b7788;">
<a class="mt-link" href="https://getorbit.dev/atlas" target="_blank" rel="noopener" style="color:#6b7788;text-decoration:none;">getorbit.dev/atlas</a><span style="color:#c9c1b2;">&nbsp;&nbsp;&middot;&nbsp;&nbsp;</span><a class="mt-link" href="https://getorbit.dev/privacy" target="_blank" rel="noopener" style="color:#6b7788;text-decoration:none;">Privacy</a>
</td>
</tr>

</table>
{{.MsoClose}}
</td>
</tr>
</table>
</body>
</html>
`))
