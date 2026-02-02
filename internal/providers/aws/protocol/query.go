package protocol

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type QueryRequest struct {
	Action string
	Params map[string]any
}

func DecodeQueryRequest(r *http.Request) (*QueryRequest, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}

	values, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, err
	}

	action := values.Get("Action")
	if action == "" {
		return nil, fmt.Errorf("missing Action parameter")
	}

	// Remove Action and Version from params before parsing
	delete(values, "Action")
	delete(values, "Version")

	params := ParseQueryParams(values)

	return &QueryRequest{
		Action: action,
		Params: params,
	}, nil
}

// EC2-style XML response: <{Action}Response><requestId>...</{Action}Response>
func EncodeEC2Response(action string, requestID string, body any) ([]byte, error) {
	wrapper := struct {
		XMLName   xml.Name
		RequestID string `xml:"requestId"`
		Return    string `xml:"return,omitempty"`
		Body      any    `xml:",innerxml"`
	}{
		XMLName:   xml.Name{Local: action + "Response"},
		RequestID: requestID,
	}

	if body == nil {
		wrapper.Return = "true"
		return marshalXML(wrapper)
	}

	bodyBytes, err := xml.Marshal(body)
	if err != nil {
		return nil, err
	}

	bodyStr := string(bodyBytes)
	// If the marshaled body has an outer element that matches the response name
	// (e.g., <AllocateAddressResponse>), strip it to avoid double-wrapping.
	// Elements that represent nested data (e.g., <vpc>, <subnetSet>) are kept as-is.
	respName := action + "Response"
	if strings.HasPrefix(bodyStr, "<"+respName+">") || strings.HasPrefix(bodyStr, "<"+respName+" ") {
		bodyStr = stripOuterElement(bodyStr)
	}
	wrapper.Body = bodyStr

	return marshalXML(wrapper)
}

// stripOuterElement removes the outermost XML element, leaving just the inner content.
func stripOuterElement(xmlStr string) string {
	start := strings.Index(xmlStr, ">")
	if start < 0 {
		return xmlStr
	}
	end := strings.LastIndex(xmlStr, "</")
	if end < 0 || end <= start {
		return xmlStr
	}
	return xmlStr[start+1 : end]
}

// IAM/ELBv2-style XML response: <{Action}Response><{Action}Result>...</{Action}Result><ResponseMetadata>...</ResponseMetadata></{Action}Response>
// The body is marshaled and placed inside <{Action}Result>. If the body's XMLName already matches
// {Action}Result, the outer element from Marshal is stripped to avoid double-wrapping.
func EncodeResultResponse(action string, requestID string, body any) ([]byte, error) {
	var innerXML string
	if body != nil {
		b, err := xml.Marshal(body)
		if err != nil {
			return nil, err
		}
		// Strip the outermost element from marshal output since we add our own <{Action}Result> wrapper
		innerXML = stripOuterElement(string(b))
	}

	result := fmt.Sprintf(`<%sResponse xmlns="https://elasticloadbalancing.amazonaws.com/doc/2015-12-01/"><%sResult>%s</%sResult><ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></%sResponse>`,
		action, action, innerXML, action, requestID, action)

	return []byte(xml.Header + result), nil
}

func EncodeIAMResponse(action string, requestID string, body any) ([]byte, error) {
	var innerXML string
	if body != nil {
		b, err := xml.Marshal(body)
		if err != nil {
			return nil, err
		}
		// Strip the outermost element from marshal output since we add our own <{Action}Result> wrapper
		innerXML = stripOuterElement(string(b))
	}

	result := fmt.Sprintf(`<%sResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><%sResult>%s</%sResult><ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></%sResponse>`,
		action, action, innerXML, action, requestID, action)

	return []byte(xml.Header + result), nil
}

// EC2-style XML error
func EncodeEC2Error(code, message, requestID string) []byte {
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Response><Errors><Error><Code>%s</Code><Message>%s</Message></Error></Errors><RequestID>%s</RequestID></Response>`,
		xmlEscape(code), xmlEscape(message), requestID))
}

// IAM/ELBv2-style XML error
func EncodeQueryError(code, message, requestID string) []byte {
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<ErrorResponse><Error><Code>%s</Code><Message>%s</Message><Type>Sender</Type></Error><RequestId>%s</RequestId></ErrorResponse>`,
		xmlEscape(code), xmlEscape(message), requestID))
}

func marshalXML(v any) ([]byte, error) {
	b, err := xml.Marshal(v)
	if err != nil {
		return nil, err
	}
	return []byte(xml.Header + string(b)), nil
}

func xmlEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}
