package chatbridge

import (
	"encoding/json"
	"errors"
	"strings"
)

type toolName struct {
	name      string
	namespace string
	custom    bool
	search    bool
}

const toolSearch = "tool_search"

func chatToolName(namespace, name string) string {
	if namespace == "" {
		return name
	}
	return namespace + "__" + name
}

func toolsInNamespace(items []any) []object {
	var tools []object
	for _, item := range items {
		tool := fields(item)
		if tool["type"] != "namespace" {
			tools = append(tools, tool)
			continue
		}
		for _, member := range array(tool["tools"]) {
			if child := fields(member); child != nil {
				child["namespace"] = tool["name"]
				tools = append(tools, child)
			}
		}
	}
	return tools
}

func (b *Bridge) chatRequest(doc object) (object, error) {
	if doc["previous_response_id"] != nil && doc["previous_response_id"] != "" ||
		doc["conversation"] != nil {
		return nil, errors.New("chat completions bridge: Chat Completions requires client-supplied conversation history")
	}
	messages, err := b.chatMessages(doc)
	if err != nil {
		return nil, err
	}
	req := object{"model": b.model, "stream": false, "messages": messages}
	for _, key := range []string{"temperature", "top_p", "parallel_tool_calls"} {
		if value := doc[key]; value != nil {
			req[key] = value
		}
	}
	if b.messages {
		if stops := array(doc["stop_sequences"]); len(stops) > 0 {
			req["stop"] = stops
		}
		if limit := doc["max_tokens"]; limit != nil {
			req["max_tokens"] = limit
		}
	} else if limit := doc["max_output_tokens"]; limit != nil {
		req["max_tokens"] = limit
	}
	format := fields(fields(doc["text"])["format"])
	if b.messages {
		format = fields(fields(doc["output_config"])["format"])
	}
	switch format["type"] {
	case "json_object":
		req["response_format"] = object{"type": "json_object"}
	case "json_schema":
		schema := object{"name": "response", "schema": format["schema"]}
		for _, key := range []string{"name", "description", "strict"} {
			if value := format[key]; value != nil {
				schema[key] = value
			}
		}
		req["response_format"] = object{"type": "json_schema", "json_schema": schema}
	}
	var tools []object
	definitions := toolsInNamespace(array(doc["tools"]))
	for _, item := range array(doc["input"]) {
		if msg := fields(item); msg["type"] == "tool_search_output" {
			definitions = append(definitions, toolsInNamespace(array(msg["tools"]))...)
		}
	}
	for _, tool := range definitions {
		kind, name := stringValue(tool["type"]), stringValue(tool["name"])
		namespace := stringValue(tool["namespace"])
		search := !b.messages && kind == toolSearch && tool["execution"] == "client"
		if search {
			name = toolSearch
		}
		wireName := chatToolName(namespace, name)
		parameters := tool["parameters"]
		switch {
		case kind == "custom" && !b.messages:
			parameters = object{"type": "object", "properties": object{"input": object{"type": "string"}}, "required": []string{"input"}, "additionalProperties": false}
		case !b.messages && (kind == "function" || search):
		case b.messages && (kind == "" || kind == "custom"):
			parameters = tool["input_schema"]
		default:
			// Hosted tools are implemented by their original provider.
			continue
		}
		if name == "" {
			return nil, errors.New("chat completions bridge: tool name is missing")
		}
		info := toolName{name: name, namespace: namespace, custom: !b.messages && kind == "custom", search: search}
		if prior, exists := b.tools[wireName]; exists {
			if prior != info {
				return nil, errors.New("chat completions bridge: ambiguous Chat Completions tool name")
			}
			continue
		}
		b.tools[wireName] = info
		function := object{"name": wireName}
		description := stringValue(tool["description"])
		if info.custom {
			description += "\nPass the complete tool input as a string in the input field."
			if format := fields(tool["format"]); format["type"] == "grammar" {
				description += "\nInput grammar:\n" + stringValue(format["definition"])
			}
		}
		if description != "" {
			function["description"] = description
		}
		if parameters != nil {
			function["parameters"] = parameters
		}
		tools = append(tools, object{"type": "function", "function": function})
	}
	if len(tools) != 0 {
		req["tools"] = tools
	}
	choice := doc["tool_choice"]
	if spec := fields(choice); spec != nil {
		switch spec["type"] {
		case "allowed_tools":
			allowed := make(map[string]bool)
			for _, entry := range array(spec["tools"]) {
				tool := fields(entry)
				allowed[chatToolName(stringValue(tool["namespace"]), stringValue(tool["name"]))] = true
				if tool["type"] == toolSearch {
					allowed[toolSearch] = true
				}
			}
			selected := tools[:0]
			for _, tool := range tools {
				if allowed[stringValue(fields(tool["function"])["name"])] {
					selected = append(selected, tool)
				}
			}
			tools, choice = selected, spec["mode"]
			if len(tools) == 0 {
				delete(req, "tools")
			} else {
				req["tools"] = tools
			}
		case "tool", "function", "custom":
			name := chatToolName(stringValue(spec["namespace"]), stringValue(spec["name"]))
			if _, found := b.tools[name]; !found {
				return nil, errors.New("chat completions bridge: requested tool is unavailable in Chat Completions")
			}
			choice = object{"type": "function", "function": object{"name": name}}
		case "any":
			choice = "required"
		case "auto", "none":
			choice = spec["type"]
		default:
			return nil, errors.New("chat completions bridge: unsupported tool choice")
		}
		if b.messages && spec["disable_parallel_tool_use"] == true && len(tools) > 0 {
			req["parallel_tool_calls"] = false
		}
	}
	if len(tools) > 0 && choice != nil {
		req["tool_choice"] = choice
	} else if choice == "required" {
		return nil, errors.New("chat completions bridge: required tools are unavailable in Chat Completions")
	}
	return req, nil
}

func (b *Bridge) chatMessages(doc object) ([]object, error) {
	var messages []object
	instructions, history := doc["instructions"], doc["input"]
	if b.messages {
		instructions, history = doc["system"], doc["messages"]
	}
	if instructions != nil && instructions != "" {
		parts, err := chatContent(instructions)
		if err != nil {
			return nil, err
		}
		messages = append(messages, object{"role": "system", "content": parts})
	}
	if text, ok := history.(string); ok {
		return append(messages, object{"role": "user", "content": text}), nil
	}
	for _, item := range array(history) {
		msg := fields(item)
		switch msg["type"] {
		case "function_call", "custom_tool_call":
			args := stringValue(msg["arguments"])
			if msg["type"] == "custom_tool_call" {
				wire, _ := json.Marshal(object{"input": msg["input"]})
				args = string(wire)
			}
			name := chatToolName(stringValue(msg["namespace"]), stringValue(msg["name"]))
			messages = appendCall(messages, msg["call_id"], name, args)
		case "function_call_output", "custom_tool_call_output":
			result, err := chatContent(msg["output"])
			if err != nil {
				return nil, err
			}
			messages = append(messages, object{"role": "tool", "tool_call_id": msg["call_id"], "content": result})
		case "reasoning", "compaction":
			// Opaque state belongs to the originating provider. Codex supplies
			// the visible conversation and tool history in the input array.
		case toolSearch + "_call":
			args, _ := json.Marshal(msg["arguments"])
			messages = appendCall(messages, msg["call_id"], toolSearch, string(args))
		case toolSearch + "_output":
			var names []string
			for _, tool := range toolsInNamespace(array(msg["tools"])) {
				names = append(names, chatToolName(stringValue(tool["namespace"]), stringValue(tool["name"])))
			}
			message := "No matching tools."
			if len(names) != 0 {
				message = "Available tools: " + strings.Join(names, ", ")
			}
			messages = append(messages, object{"role": "tool", "tool_call_id": msg["call_id"], "content": message})
		case "web_search_call":
			// Provider-managed web search has no equivalent Chat message.
		case nil, "", "message":
			converted, err := appendMessage(messages, msg)
			if err != nil {
				return nil, err
			}
			messages = converted
		default:
			return nil, errors.New("chat completions bridge: unsupported conversation item")
		}
	}
	if len(messages) == 0 || history == nil {
		return nil, errors.New("chat completions bridge: client conversation is missing")
	}
	return messages, nil
}

func appendMessage(messages []object, msg object) ([]object, error) {
	role := stringValue(msg["role"])
	switch role {
	case "developer":
		role = "system"
	case "user", "assistant", "system":
	default:
		return nil, errors.New("chat completions bridge: unsupported message role")
	}
	if content, ok := msg["content"].(string); ok {
		return append(messages, object{"role": role, "content": content}), nil
	}
	var visible []any
	var results []object
	var calls []object
	for _, item := range array(msg["content"]) {
		part := fields(item)
		switch part["type"] {
		case "tool_result":
			content, err := chatContent(part["content"])
			if err != nil {
				return nil, err
			}
			results = append(results, object{"role": "tool", "tool_call_id": part["tool_use_id"], "content": content})
		case "tool_use":
			content, _ := json.Marshal(part["input"])
			calls = append(calls, chatCall(part["id"], part["name"], string(content)))
		case "thinking", "redacted_thinking":
		default:
			visible = append(visible, item)
		}
	}
	messages = append(messages, results...)
	if len(visible) == 0 && len(calls) == 0 {
		return messages, nil
	}
	content, err := chatContent(visible)
	if err != nil {
		return nil, err
	}
	output := object{"role": role, "content": content}
	if len(calls) != 0 {
		output["tool_calls"] = calls
	}
	return append(messages, output), nil
}

func chatCall(id, name any, args string) object {
	return object{"id": id, "type": "function", "function": object{"name": name, "arguments": args}}
}

func appendCall(messages []object, id, name any, args string) []object {
	call := chatCall(id, name, args)
	if len(messages) > 0 {
		last := messages[len(messages)-1]
		if last["role"] == "assistant" {
			calls, _ := last["tool_calls"].([]object)
			last["tool_calls"] = append(calls, call)
			return messages
		}
	}
	return append(messages, object{"role": "assistant", "content": nil, "tool_calls": []object{call}})
}

func chatContent(value any) (any, error) {
	if text, ok := value.(string); ok {
		return text, nil
	}
	parts := make([]object, 0)
	var text strings.Builder
	hasImage := false
	for _, item := range array(value) {
		part := fields(item)
		switch part["type"] {
		case "text", "input_text", "output_text":
			content := stringValue(part["text"])
			parts = append(parts, object{"type": "text", "text": content})
			text.WriteString(content)
		case "image", "input_image":
			source := fields(part["source"])
			url := stringValue(part["image_url"])
			if source["type"] == "base64" {
				url = "data:" + stringValue(source["media_type"]) + ";base64," + stringValue(source["data"])
			} else if source["type"] == "url" {
				url = stringValue(source["url"])
			}
			if url == "" {
				return nil, errors.New("chat completions bridge: image data or URL is missing")
			}
			hasImage = true
			parts = append(parts, object{"type": "image_url", "image_url": object{"url": url}})
		default:
			return nil, errors.New("chat completions bridge: unsupported message content")
		}
	}
	if hasImage {
		return parts, nil
	}
	return text.String(), nil
}
