package store

import "strings"

// InstagramStoryAuthorPrefix namespaces provider IDs away from numeric bridge chat IDs.
const InstagramStoryAuthorPrefix = "story-author:"

func IsInstagramStoryAuthor(network, nativeID string) bool {
	return network == "instagram" && strings.HasPrefix(nativeID, InstagramStoryAuthorPrefix)
}
