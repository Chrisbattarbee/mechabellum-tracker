package tracker

import (
	"bytes"
	"encoding/xml"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var battleIDPattern = regexp.MustCompile(`20\d{6}--\d+`)

type battleRecordXML struct {
	PlayerRecords []battlePlayerRecord `xml:"playerRecords>PlayerRecord"`
}

type battlePlayerRecord struct {
	ID   string `xml:"id"`
	Name string `xml:"name"`
}

func ParseReplayFile(path string) (ReplayMetadata, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ReplayMetadata{}, err
	}

	meta := ReplayMetadata{
		Path: path,
	}
	meta.BattleID = extractBattleID(path, data)

	xmlStart := bytes.Index(data, []byte(`<?xml version="1.0"`))
	if xmlStart >= 0 {
		xmlEnd := bytes.Index(data[xmlStart:], []byte(`</BattleRecord>`))
		if xmlEnd >= 0 {
			xmlBlob := data[xmlStart : xmlStart+xmlEnd+len(`</BattleRecord>`)]
			var record battleRecordXML
			if err := xml.Unmarshal(xmlBlob, &record); err == nil {
				for _, player := range record.PlayerRecords {
					name := strings.TrimSpace(player.Name)
					if name == "" {
						continue
					}
					meta.Participants = append(meta.Participants, ReplayParticipant{
						UserID: strings.TrimSpace(player.ID),
						Name:   name,
					})
				}
			}
		}
	}

	return meta, nil
}

func extractBattleID(path string, data []byte) string {
	if match := battleIDPattern.FindString(filepath.Base(path)); match != "" {
		return match
	}
	return battleIDPattern.FindString(string(data))
}
