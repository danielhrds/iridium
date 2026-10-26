package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

const modelJSONLimit = 4 << 20

func DecodeProject(data []byte) (Project, error) {
	var project Project
	if err := decodeJSON(data, &project); err != nil {
		return Project{}, err
	}

	if err := project.Validate(); err != nil {
		return Project{}, err
	}

	return project, nil
}

func DecodeExportRequest(data []byte) (ExportRequest, error) {
	var request ExportRequest
	if err := decodeJSON(data, &request); err != nil {
		return ExportRequest{}, err
	}

	if err := request.Validate(); err != nil {
		return ExportRequest{}, err
	}

	return request, nil
}

func decodeJSON(data []byte, target any) error {
	if len(data) > modelJSONLimit {
		return errors.New("model JSON exceeds the 4 MiB limit")
	}

	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' {
		return errors.New("model JSON must contain an object")
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}

	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("unexpected trailing model JSON")
	}

	return nil
}
