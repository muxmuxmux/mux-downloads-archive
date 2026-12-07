package exports

import (
	"regexp"
	"strings"
)

var (
	linkedinReadySubject = regexp.MustCompile(`^(?:(?:a copy of )?your )?(?:linkedin )?(?:data(?: archive)?|archive) (?:is )?ready(?: to download| for download)?$`)
	metaReadySubject     = regexp.MustCompile(`^(?:a copy of )?your (?:(facebook|instagram|meta) )?(?:information|data(?: archive)?|download|export) is ready(?: to (?:download|be downloaded)| for download)?$`)
	metaReadyRequest     = regexp.MustCompile(`^the information you requested for (facebook|instagram) is now available to download[.,!?]?(?: |$)`)
)

// ProviderReadyNetwork recognizes email metadata for a UI shortcut. The email never provides
// a request, signed URL, provider account ID or archive authorization.
func ProviderReadyNetwork(mail ReadyMail, subject, text string) string {
	if len(subject) > 256 || !mail.Authenticated() || !mail.BoundTo(mail.MailboxAddress) {
		return ""
	}
	subject = strings.TrimRight(strings.Join(strings.Fields(strings.ToLower(subject)), " "), ".!")
	_, domain, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mail.From)), "@")
	switch domain {
	case "linkedin.com", "e.linkedin.com", "el.linkedin.com", "cs.linkedin.com":
		if linkedinReadySubject.MatchString(subject) {
			return "linkedin"
		}
	case "facebookmail.com", "facebook.com", "meta.com", "account.meta.com", "mail.instagram.com", "instagram.com":
		match := metaReadySubject.FindStringSubmatch(subject)
		if match == nil {
			return ""
		}
		switch metaReadyService(match[1], text) {
		case "facebook":
			return "messenger"
		case "instagram":
			return "instagram"
		}
	}
	return ""
}

// Accounts Center can export both services. The ready subject and statements in the email
// text must name exactly one distinct service.
func metaReadyService(service, text string) string {
	if service == "meta" {
		service = ""
	}
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimRight(strings.Join(strings.Fields(strings.ToLower(line)), " "), ".!")
		match := metaReadySubject.FindStringSubmatch(line)
		if match == nil {
			match = metaReadyRequest.FindStringSubmatch(line)
		}
		if match == nil || (match[1] != "facebook" && match[1] != "instagram") {
			continue
		}
		if service != "" && service != match[1] {
			return ""
		}
		service = match[1]
	}
	return service
}
