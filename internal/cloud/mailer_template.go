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
// Visual language follows the Memtwig obsidian-jade kit (cloud/web .dark tokens,
// .onboarding-glow-panel, auth_pages.go): an #050706 canvas, a #0a0e0c card with an
// emerald-tinted hairline, a full-bleed hero cell whose background is the jade
// lava-lamp glow (/email-hero.png, a still of .onboarding-glow-panel) with the live
// HTML brand lockup and eyebrow sitting on top of it. The PNG's bottom rows are solid
// #0a0e0c, so the glow melts into the card body; weight-500 type and monospace for
// technical tokens.
//
// Rendering rules, chosen for real inbox compatibility (Apple Mail, Gmail web/app,
// Outlook desktop/web, Mailbox.org, Fastmail):
//   - table layout + inline CSS only; the <style> block is progressive enhancement
//     (mobile padding, hover) and nothing breaks when a client strips it;
//   - dark-first (color-scheme: dark) with bgcolor fallbacks on every surface, so
//     Outlook (no CSS gradients) still renders solid obsidian/jade;
//   - all copy, brand and eyebrow are live HTML text, never baked into images: with
//     images blocked the hero cell degrades to a #0b2a19 jade field and the twig
//     mark to a plain #58cc7d tile; Outlook desktop gets the backdrop through VML;
//   - no <svg> (Gmail strips it): both images are PNGs served publicly
//     (/email-hero.png, /email-mark.png);
//   - every dynamic value goes through html/template contextual escaping.

// magicLinkEmail is the rendered message handed to the mail provider.
type magicLinkEmail struct {
	Subject string
	HTML    string
	Text    string
}

type magicLinkEmailData struct {
	Preheader string
	Eyebrow   string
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
	// HeroVMLOpen/HeroVMLClose wrap the hero lockup in an Outlook VML rect that paints
	// /email-hero.png (Outlook ignores CSS background images). Built from constants only.
	HeroVMLOpen  template.HTML
	HeroVMLClose template.HTML
}

const (
	msoGhostOpen  = `<!--[if mso]><table role="presentation" width="520" align="center" cellpadding="0" cellspacing="0" border="0"><tr><td><![endif]-->`
	msoGhostClose = `<!--[if mso]></td></tr></table><![endif]-->`

	// Hero backdrop is 1040x380 (2x of 520x190); the VML rect matches it exactly.
	heroVMLOpen  = `<!--[if gte mso 9]><v:rect xmlns:v="urn:schemas-microsoft-com:vml" fill="true" stroke="false" style="width:520px;height:190px;"><v:fill type="frame" src="` + emailHeroURL + `" color="#0b2a19" /><v:textbox inset="0,0,0,0"><![endif]-->`
	heroVMLClose = `<!--[if gte mso 9]></v:textbox></v:rect><![endif]-->`
)

// renderMagicLinkEmail builds subject, HTML and plain-text bodies for a magic link.
// purpose "signup" renders the confirmation variant; anything else is a sign-in.
func renderMagicLinkEmail(email, linkURL, purpose string) (magicLinkEmail, error) {
	minutes := int(DefaultMagicLinkTTL / time.Minute)
	d := magicLinkEmailData{
		Email:    email,
		Link:     linkURL,
		Minutes:  minutes,
		MarkURL:  emailMarkURL,
		HeroURL:  emailHeroURL,
		MsoOpen:  template.HTML(msoGhostOpen),
		MsoClose: template.HTML(msoGhostClose),

		HeroVMLOpen:  template.HTML(heroVMLOpen),
		HeroVMLClose: template.HTML(heroVMLClose),
	}
	subject := "Sign in to Memtwig Cloud"
	if purpose == "signup" {
		subject = "Confirm your email for Memtwig Cloud"
		d.Eyebrow = "VERIFY EMAIL"
		d.Heading = "Confirm your email"
		d.Preheader = fmt.Sprintf("One click to finish setting up Memtwig Cloud. The link expires in %d minutes.", minutes)
		d.LeadPre = "Confirm "
		d.LeadPost = " to finish creating your Memtwig Cloud account."
		d.CTA = "Confirm email"
	} else {
		d.Eyebrow = "ONE-TIME SIGN-IN"
		d.Heading = "Sign in to Memtwig Cloud"
		d.Preheader = fmt.Sprintf("Your one-time sign-in link. It expires in %d minutes.", minutes)
		d.LeadPre = "Here is your one-time link to sign in as "
		d.LeadPost = "."
		d.CTA = "Sign in to Memtwig Cloud"
	}

	var buf bytes.Buffer
	if err := magicLinkHTML.Execute(&buf, d); err != nil {
		return magicLinkEmail{}, err
	}

	var text strings.Builder
	text.WriteString(d.Heading + "\n\n")
	text.WriteString(d.LeadPre + email + d.LeadPost + "\n")
	fmt.Fprintf(&text, "This link works once and expires in %d minutes.\n\n", minutes)
	text.WriteString(linkURL + "\n\n")
	text.WriteString("Didn't request this? You can safely ignore this email.\n\n")
	text.WriteString("memtwig cloud · app.memtwig.com · memtwig.com\n")

	return magicLinkEmail{Subject: subject, HTML: buf.String(), Text: text.String()}, nil
}

var magicLinkHTML = template.Must(template.New("magic-link").Parse(`<!DOCTYPE html>
<html lang="en" xmlns:v="urn:schemas-microsoft-com:vml" xmlns:o="urn:schemas-microsoft-com:office:office">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="x-apple-disable-message-reformatting">
<meta name="format-detection" content="telephone=no, date=no, address=no, email=no, url=no">
<meta name="color-scheme" content="dark">
<meta name="supported-color-schemes" content="dark">
<title>{{.Heading}}</title>
<style>
:root{color-scheme:dark;supported-color-schemes:dark}
body{margin:0;padding:0;width:100%;background-color:#050706;-webkit-text-size-adjust:100%;-ms-text-size-adjust:100%}
a.mt-cta:hover{background-color:#6ad690 !important}
a.mt-foot:hover{color:#edf1ee !important}
@media (max-width:600px){
  .mt-outer{padding:16px 12px 28px !important}
  .mt-hero{height:168px !important}
  .mt-hero-in{padding-top:36px !important}
  .mt-body{padding:6px 24px 28px !important}
  .mt-h1{font-size:22px !important;line-height:28px !important}
  .mt-lead{font-size:14px !important}
  .mt-meta{font-size:10px !important;padding:9px 4px !important;letter-spacing:0 !important}
  .mt-footer{font-size:11px !important;padding:20px 8px 0 !important}
}
</style>
</head>
<body bgcolor="#050706" style="margin:0;padding:0;background-color:#050706;">
<div style="display:none;max-height:0;max-width:0;overflow:hidden;opacity:0;mso-hide:all;font-size:1px;line-height:1px;color:#050706;">{{.Preheader}}&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;&#8199;&#847;</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#050706" style="background-color:#050706;background-image:radial-gradient(ellipse 70% 360px at 50% 0%, rgba(47, 174, 93, 0.10) 0%, rgba(5, 7, 6, 0) 100%);">
<tr>
<td class="mt-outer" align="center" style="padding:40px 16px 40px;">
{{.MsoOpen}}
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="width:100%;max-width:520px;">
<tr>
<td>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#0a0e0c" style="width:100%;background-color:#0a0e0c;border:1px solid #1b2822;border-radius:18px;border-collapse:separate;overflow:hidden;">
<tr>
<td class="mt-hero" align="center" valign="top" height="190" bgcolor="#0b2a19" background="{{.HeroURL}}" style="height:190px;padding:0;background-color:#0b2a19;background-image:url('{{.HeroURL}}');background-size:cover;background-position:center top;background-repeat:no-repeat;border-radius:17px 17px 0 0;">
{{.HeroVMLOpen}}
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0">
<tr>
<td class="mt-hero-in" align="center" valign="top" style="padding:46px 16px 0;">
<table role="presentation" align="center" cellpadding="0" cellspacing="0" border="0" style="margin:0 auto;">
<tr>
<td bgcolor="#0a1912" style="padding:7px 18px 7px 7px;background-color:#0a1912;background-color:rgba(5, 10, 8, 0.55);border:1px solid rgba(255, 255, 255, 0.16);border-radius:999px;box-shadow:inset 0 1px 0 rgba(255, 255, 255, 0.08), 0 12px 32px -12px rgba(0, 0, 0, 0.6);">
<table role="presentation" cellpadding="0" cellspacing="0" border="0">
<tr>
<td width="32" height="32" bgcolor="#58cc7d" valign="middle" style="width:32px;height:32px;background-color:#58cc7d;border-radius:16px;font-size:0;line-height:0;"><img src="{{.MarkURL}}" width="32" height="32" alt="Memtwig" style="display:block;border:0;border-radius:16px;width:32px;height:32px;outline:none;text-decoration:none;" /></td>
<td valign="middle" style="padding-left:11px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:17px;line-height:32px;font-weight:500;letter-spacing:-0.02em;color:#ffffff;white-space:nowrap;">Memtwig Cloud</td>
</tr>
</table>
</td>
</tr>
</table>
<table role="presentation" align="center" cellpadding="0" cellspacing="0" border="0" style="margin:14px auto 0;">
<tr>
<td bgcolor="#08130d" style="padding:5px 12px 5px 11px;background-color:#08130d;background-color:rgba(5, 10, 8, 0.55);border:1px solid rgba(106, 214, 144, 0.28);border-radius:999px;">
<table role="presentation" cellpadding="0" cellspacing="0" border="0">
<tr>
<td valign="middle" style="padding-right:7px;font-size:0;line-height:0;"><span style="display:inline-block;width:6px;height:6px;border-radius:3px;background-color:#58cc7d;box-shadow:0 0 8px rgba(88, 204, 125, 0.9);font-size:0;line-height:0;">&nbsp;</span></td>
<td valign="middle" style="font-family:'JetBrains Mono',ui-monospace,SFMono-Regular,Menlo,Consolas,'Liberation Mono',monospace;font-size:10.5px;line-height:16px;font-weight:500;letter-spacing:0.1em;text-transform:uppercase;color:#a6f0c0;white-space:nowrap;">{{.Eyebrow}}</td>
</tr>
</table>
</td>
</tr>
</table>
</td>
</tr>
</table>
{{.HeroVMLClose}}
</td>
</tr>
<tr>
<td class="mt-body" bgcolor="#0a0e0c" style="padding:8px 40px 34px;background-color:#0a0e0c;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;">

<h1 class="mt-h1" style="margin:0;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:26px;line-height:32px;font-weight:500;letter-spacing:-0.03em;color:#edf1ee;">{{.Heading}}</h1>
<p class="mt-lead" style="margin:10px 0 0;font-size:15px;line-height:1.6;color:#9aa8a0;">{{.LeadPre}}<span style="color:#edf1ee;font-weight:500;">{{.Email}}</span>{{.LeadPost}}</p>

<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin:26px 0 0;">
<tr>
<td align="center" height="48" valign="middle" bgcolor="#58cc7d" style="height:48px;background-color:#58cc7d;background-image:linear-gradient(180deg,#68d98c 0%,#4cc071 100%);border-radius:10px;box-shadow:inset 0 1px 0 rgba(255, 255, 255, 0.28), 0 10px 30px -8px rgba(88, 204, 125, 0.55);">
<a class="mt-cta" href="{{.Link}}" target="_blank" rel="noopener" style="display:block;padding:14px 24px;border-radius:10px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:15px;line-height:20px;font-weight:500;letter-spacing:-0.01em;color:#041008;text-align:center;text-decoration:none;">{{.CTA}}</a>
</td>
</tr>
</table>

<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="#0f1613" style="margin:12px 0 0;background-color:#0f1613;border:1px solid #1a2620;border-radius:10px;border-collapse:separate;">
<tr>
<td class="mt-meta" align="center" width="35%" style="padding:9px 8px;font-family:'JetBrains Mono',ui-monospace,SFMono-Regular,Menlo,Consolas,'Liberation Mono',monospace;font-size:11px;line-height:16px;letter-spacing:0.02em;color:#9aa8a0;white-space:nowrap;"><span style="color:#58cc7d;">&#9679;</span>&nbsp;expires&nbsp;{{.Minutes}}m</td>
<td class="mt-meta" align="center" width="27%" style="padding:9px 8px;border-left:1px solid #1a2620;font-family:'JetBrains Mono',ui-monospace,SFMono-Regular,Menlo,Consolas,'Liberation Mono',monospace;font-size:11px;line-height:16px;letter-spacing:0.02em;color:#9aa8a0;white-space:nowrap;">single-use</td>
<td class="mt-meta" align="center" width="38%" style="padding:9px 8px;border-left:1px solid #1a2620;font-family:'JetBrains Mono',ui-monospace,SFMono-Regular,Menlo,Consolas,'Liberation Mono',monospace;font-size:11px;line-height:16px;letter-spacing:0.02em;color:#9aa8a0;white-space:nowrap;">app.memtwig.com</td>
</tr>
</table>

<p style="margin:30px 0 0;font-size:12.5px;line-height:20px;color:#5e6e66;">Button not working? Paste this link into your browser:</p>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin:8px 0 0;table-layout:fixed;">
<tr>
<td bgcolor="#0d1310" style="background-color:#0d1310;border:1px solid #16201b;border-radius:8px;padding:11px 13px;font-family:'JetBrains Mono',ui-monospace,SFMono-Regular,Menlo,Consolas,'Liberation Mono',monospace;font-size:11.5px;line-height:18px;color:#5e6e66;word-break:break-all;overflow-wrap:anywhere;"><a href="{{.Link}}" target="_blank" rel="noopener" style="color:#7d8c84;text-decoration:none;word-break:break-all;">{{.Link}}</a></td>
</tr>
</table>

<p style="margin:20px 0 0;font-size:12.5px;line-height:20px;color:#5e6e66;">Didn't request this? You can safely ignore this email.</p>

</td>
</tr>
</table>
</td>
</tr>
<tr>
<td class="mt-footer" align="center" style="padding:22px 16px 0;font-family:'JetBrains Mono',ui-monospace,SFMono-Regular,Menlo,Consolas,'Liberation Mono',monospace;font-size:11.5px;line-height:20px;color:#5e6e66;">
<span style="white-space:nowrap;">memtwig&nbsp;cloud</span><span style="color:#2a3830;">&nbsp;&nbsp;·&nbsp;&nbsp;</span><a class="mt-foot" href="https://app.memtwig.com" target="_blank" rel="noopener" style="color:#5e6e66;text-decoration:none;white-space:nowrap;">app.memtwig.com</a><span style="color:#2a3830;">&nbsp;&nbsp;·&nbsp;&nbsp;</span><a href="https://memtwig.com" target="_blank" rel="noopener" style="color:#58cc7d;text-decoration:none;white-space:nowrap;">memtwig.com</a>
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
