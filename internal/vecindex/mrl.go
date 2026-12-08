package vecindex

import "strings"

// mrlFamilies lists embedding model families verified to be trained with
// Matryoshka Representation Learning, where prefix truncation (vec[:k]) is safe.
var mrlFamilies = []string{
	"qwen3-embedding",
	"embeddinggemma",
	"text-embedding-3",
	"snowflake-arctic-embed",
	"jina-embeddings-v3",
	"jina-embeddings-v4",
	"nomic-embed-text-v1.5",
	"nomic-embed-text-v2",
	"voyage-3",
	"gemini-embedding",
}

// nonMRL lists models explicitly known NOT to support prefix truncation. They
// are checked first so a substring match cannot accidentally enable MRL.
var nonMRL = []string{"bge-m3", "bge-large", "bge-base", "bge-small", "e5-", "multilingual-e5", "text-embedding-ada"}

// SupportsMRL reports whether embeddings of model may be safely truncated to a
// prefix (Matryoshka). Unknown models default to false: never truncate blindly.
// bge-m3 (memtwig's historical default) is explicitly NOT Matryoshka-trained.
func SupportsMRL(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return false
	}
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	for _, f := range nonMRL {
		if strings.Contains(m, f) {
			return false
		}
	}
	for _, f := range mrlFamilies {
		if strings.Contains(m, f) {
			return true
		}
	}
	return false
}
