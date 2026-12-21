package model

type TopicNode struct {
	Title      string   `json:"title"`
	ConceptIDs []string `json:"concept_ids"`
}

type TopicCluster struct {
	TopicID    string         `json:"topic_id"`
	Title      string         `json:"title"`
	Intro      string         `json:"intro"`
	ConceptIDs []string       `json:"concept_ids"`
	Subtopics  []TopicNode    `json:"subtopics"`
	TagCounts  map[string]int `json:"tag_counts,omitempty"`
}

type MapTree struct {
	Topics       []TopicCluster      `json:"topics"`
	Concepts     []Concept           `json:"concepts"`
	Edges        []Link              `json:"edges"`
	CardConcepts map[string][]string `json:"card_concepts,omitempty"`
	// ConceptTagCounts maps concept_id to book-tag distribution (distinct books per tag).
	ConceptTagCounts map[string]map[string]int `json:"concept_tag_counts,omitempty"`
	// DomainSplits maps book_id -> surface -> domain-qualified canonical name.
	DomainSplits map[string]map[string]string `json:"domain_splits,omitempty"`
}
