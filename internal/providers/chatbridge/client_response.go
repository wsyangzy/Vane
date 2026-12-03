package chatbridge

import (
	"encoding/json"
	"errors"
	"fmt"
)

func (b *Bridge) claudeResponse(answer completion) ([]byte, error) {
	stop := "end_turn"
	switch answer.finish {
	case "length":
		stop = "max_tokens"
	case "tool_calls":
		stop = "tool_use"
	case "content_filter":
		stop = "refusal"
	}
	cached := min(tokens(answer.usage, "prompt_tokens"), tokens(fields(answer.usage["prompt_tokens_details"]), "cached_tokens"))
	usage := object{
		"input_tokens":            tokens(answer.usage, "prompt_tokens") - cached,
		"output_tokens":           tokens(answer.usage, "completion_tokens"),
		"cache_read_input_tokens": cached,
	}
	blocks := make([]object, 0, 1+len(answer.calls))
	if text := answer.text + answer.refusal; text != "" {
		blocks = append(blocks, object{"type": "text", "text": text})
	}
	for _, call := range answer.calls {
		input, err := decodeObject([]byte(call.arguments))
		if err != nil {
			return nil, errors.New("chat completions bridge: Claude tool input must be an object")
		}
		blocks = append(blocks, object{"type": "tool_use", "id": call.id, "name": call.name, "input": input})
	}
	message := object{
		"id": "msg_" + answer.id, "type": "message", "role": "assistant", "model": answer.model,
		"content": blocks, "stop_reason": stop, "stop_sequence": nil, "usage": usage,
	}
	if !b.stream {
		return json.Marshal(message)
	}
	message["content"], message["stop_reason"] = []object{}, nil
	message["usage"] = object{"input_tokens": usage["input_tokens"], "cache_read_input_tokens": cached, "output_tokens": 0}
	var stream eventStream
	stream.write("message_start", object{"message": message})
	for index, block := range blocks {
		if block["type"] == "text" {
			stream.write("content_block_start", object{"index": index, "content_block": object{"type": "text", "text": ""}})
			textDeltas(stringValue(block["text"]), func(delta string) {
				stream.write("content_block_delta", object{"index": index, "delta": object{"type": "text_delta", "text": delta}})
			})
		} else {
			stream.write("content_block_start", object{"index": index, "content_block": object{
				"type": "tool_use", "id": block["id"], "name": block["name"], "input": object{},
			}})
			args, err := json.Marshal(block["input"])
			if err != nil {
				return nil, err
			}
			textDeltas(string(args), func(delta string) {
				stream.write("content_block_delta", object{"index": index, "delta": object{"type": "input_json_delta", "partial_json": delta}})
			})
		}
		stream.write("content_block_stop", object{"index": index})
	}
	stream.write("message_delta", object{"delta": object{"stop_reason": stop, "stop_sequence": nil}, "usage": usage})
	stream.write("message_stop", object{})
	return stream.body.Bytes(), stream.err
}

func (b *Bridge) codexResponse(answer completion) ([]byte, error) {
	input, output := tokens(answer.usage, "prompt_tokens"), tokens(answer.usage, "completion_tokens")
	usage := object{
		"input_tokens": input, "output_tokens": output, "total_tokens": input + output,
		"input_tokens_details":  object{"cached_tokens": min(input, tokens(fields(answer.usage["prompt_tokens_details"]), "cached_tokens"))},
		"output_tokens_details": object{"reasoning_tokens": min(output, tokens(fields(answer.usage["completion_tokens_details"]), "reasoning_tokens"))},
	}
	status := "completed"
	var incomplete any
	if answer.finish == "length" {
		status, incomplete = "incomplete", object{"reason": "max_output_tokens"}
	} else if answer.finish == "content_filter" {
		status, incomplete = "incomplete", object{"reason": "content_filter"}
	}
	response := object{
		"id": "resp_" + answer.id, "object": "response", "created_at": answer.created,
		"model": answer.model, "status": status, "error": nil, "incomplete_details": incomplete, "usage": usage,
	}
	items := make([]object, 0, 1+len(answer.calls))
	parts := make([]object, 0, 2)
	if answer.text != "" {
		parts = append(parts, object{"type": "output_text", "text": answer.text, "annotations": []any{}, "logprobs": []any{}})
	}
	if answer.refusal != "" {
		parts = append(parts, object{"type": "refusal", "refusal": answer.refusal})
	}
	if len(parts) != 0 {
		items = append(items, object{"type": "message", "id": "msg_" + answer.id, "role": "assistant", "status": status, "content": parts})
	}
	for i, call := range answer.calls {
		tool := b.tools[call.name]
		item := object{
			"type": "function_call", "id": fmt.Sprintf("fc_%s_%d", answer.id, i),
			"status": status, "call_id": call.id, "name": call.name, "arguments": call.arguments,
		}
		if tool.namespace != "" {
			item["name"], item["namespace"] = tool.name, tool.namespace
			if !tool.custom {
				item["encrypted_function_args"] = []any{}
			}
		}
		if tool.custom {
			wrapped, err := decodeObject([]byte(call.arguments))
			input, ok := wrapped["input"].(string)
			if err != nil || !ok {
				return nil, errors.New("chat completions bridge: invalid custom tool input")
			}
			item["type"], item["input"] = "custom_tool_call", input
			item["id"] = fmt.Sprintf("ctc_%s_%d", answer.id, i)
			delete(item, "arguments")
		} else if tool.search {
			args, err := decodeObject([]byte(call.arguments))
			if err != nil {
				return nil, errors.New("chat completions bridge: invalid tool search input")
			}
			item["type"], item["execution"], item["arguments"] = toolSearch+"_call", "client", args
			item["id"] = fmt.Sprintf("tsc_%s_%d", answer.id, i)
			delete(item, "name")
		}
		items = append(items, item)
	}
	response["output"] = items
	if !b.stream {
		return json.Marshal(response)
	}
	var stream eventStream
	stream.numbered = true
	start := object{
		"id": response["id"], "object": "response", "created_at": answer.created, "model": answer.model,
		"status": "in_progress", "output": []object{}, "usage": nil, "error": nil, "incomplete_details": nil,
	}
	stream.write("response.created", object{"response": start})
	stream.write("response.in_progress", object{"response": start})
	for i, item := range items {
		stream.codexItem(i, item)
	}
	stream.write("response."+status, object{"response": response})
	return stream.body.Bytes(), stream.err
}

func (s *eventStream) codexItem(index int, item object) {
	kind := stringValue(item["type"])
	start := object{"type": kind, "id": item["id"], "status": "in_progress"}
	if kind == "message" {
		start["role"], start["content"] = "assistant", []object{}
	} else if kind == toolSearch+"_call" {
		start["call_id"], start["execution"], start["arguments"] = item["call_id"], "client", object{}
	} else {
		start["call_id"], start["name"] = item["call_id"], item["name"]
		if item["namespace"] != nil {
			start["namespace"] = item["namespace"]
		}
		if args := item["encrypted_function_args"]; args != nil {
			start["encrypted_function_args"] = args
		}
	}
	key, event := "arguments", "function_call_arguments"
	if kind == "custom_tool_call" {
		key, event = "input", "custom_tool_call_input"
	}
	if kind != "message" && kind != toolSearch+"_call" {
		start[key] = ""
	}
	s.write("response.output_item.added", object{"output_index": index, "item": start})
	if kind == "message" {
		for contentIndex, part := range item["content"].([]object) {
			s.codexPart(index, contentIndex, item["id"], part)
		}
	} else if kind != toolSearch+"_call" {
		args := stringValue(item[key])
		textDeltas(args, func(delta string) {
			s.write("response."+event+".delta", object{"item_id": item["id"], "output_index": index, "delta": delta})
		})
		s.write("response."+event+".done", object{"item_id": item["id"], "output_index": index, "name": item["name"], key: args})
	}
	s.write("response.output_item.done", object{"output_index": index, "item": item})
}

func (s *eventStream) codexPart(outputIndex, contentIndex int, id any, part object) {
	event, key := stringValue(part["type"]), "text"
	start := object{"type": event, "text": "", "annotations": []any{}, "logprobs": []any{}}
	if event == "refusal" {
		key, start = "refusal", object{"type": event, "refusal": ""}
	}
	payload := func() object {
		return object{"item_id": id, "output_index": outputIndex, "content_index": contentIndex}
	}
	added := payload()
	added["part"] = start
	s.write("response.content_part.added", added)
	textDeltas(stringValue(part[key]), func(delta string) {
		data := payload()
		data["delta"] = delta
		if key == "text" {
			data["logprobs"] = []any{}
		}
		s.write("response."+event+".delta", data)
	})
	done := payload()
	done[key] = part[key]
	if key == "text" {
		done["logprobs"] = []any{}
	}
	s.write("response."+event+".done", done)
	last := payload()
	last["part"] = part
	s.write("response.content_part.done", last)
}
