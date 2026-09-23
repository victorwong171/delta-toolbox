package parser

import (
	"encoding/json"
	"testing"
)

func TestMetaAndArtistUnmarshalJSON(t *testing.T) {
	tests := []struct {
		name         string
		jsonInput    string
		expectedName string
		expectedArt  []Artist
	}{
		{
			name:         "Standard array of 2-element tuples",
			jsonInput:    `{"musicName":"Song1","artist":[["Artist One",101],["Artist Two",102]]}`,
			expectedName: "Song1",
			expectedArt: []Artist{
				{Name: "Artist One", Id: float64(101)},
				{Name: "Artist Two", Id: float64(102)},
			},
		},
		{
			name:         "Array of objects",
			jsonInput:    `{"musicName":"Song2","artist":[{"name":"Artist Obj","id":201}]}`,
			expectedName: "Song2",
			expectedArt: []Artist{
				{Name: "Artist Obj", Id: float64(201)},
			},
		},
		{
			name:         "Single object format",
			jsonInput:    `{"musicName":"Song3","artist":{"name":"Single Obj","id":301}}`,
			expectedName: "Song3",
			expectedArt: []Artist{
				{Name: "Single Obj", Id: float64(301)},
			},
		},
		{
			name:         "Single string format",
			jsonInput:    `{"musicName":"Song4","artist":"Single String"}`,
			expectedName: "Song4",
			expectedArt: []Artist{
				{Name: "Single String", Id: nil},
			},
		},
		{
			name:         "Null artist format",
			jsonInput:    `{"musicName":"Song5","artist":null}`,
			expectedName: "Song5",
			expectedArt:  nil,
		},
		{
			name:         "Empty artist array",
			jsonInput:    `{"musicName":"Song6","artist":[]}`,
			expectedName: "Song6",
			expectedArt:  []Artist{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var m Meta
			err := json.Unmarshal([]byte(tt.jsonInput), &m)
			if err != nil {
				t.Fatalf("unexpected unmarshal error: %v", err)
			}
			if m.Name != tt.expectedName {
				t.Errorf("expected musicName %q, got %q", tt.expectedName, m.Name)
			}
			if len(m.Artists) != len(tt.expectedArt) {
				t.Fatalf("expected %d artists, got %d", len(tt.expectedArt), len(m.Artists))
			}
			for i, art := range tt.expectedArt {
				if m.Artists[i].Name != art.Name {
					t.Errorf("artist %d: expected Name %q, got %q", i, art.Name, m.Artists[i].Name)
				}
				if m.Artists[i].Id != art.Id {
					t.Errorf("artist %d: expected Id %v, got %v", i, art.Id, m.Artists[i].Id)
				}
			}
		})
	}
}
