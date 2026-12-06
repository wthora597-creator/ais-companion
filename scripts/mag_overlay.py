"""Prepare generation fixes against the pinned upstream Mag source on both platforms."""
from pathlib import Path


def replace_once(source: str, expected: str, replacement: str) -> str:
    if source.count(expected) != 1:
        raise ValueError(f"Unexpected pinned Mag source near {expected!r}")
    return source.replace(expected, replacement, 1)


def build_generation_overlays(mag: Path, work: Path) -> dict[str, str]:
    upstream = mag / "internal/aistudio"
    generate = (upstream / "generate.go").read_text(encoding="utf-8")
    generate = replace_once(
        generate,
        "regenerated < regenerations && regenerable(",
        "regenerated < regenerations && !companionSingleAttempt(ctx) && regenerable(",
    )
    generate = replace_once(
        generate,
        "\t\t\t} else if usage != nil && send(Event{Kind: EventUsage, Usage: usage}) != nil {",
        "\t\t\t} else if usage != nil && send(Event{Kind: EventUsage, Usage: usage, FrameUsage: usage}) != nil {",
    )
    generate = replace_once(
        generate,
        "\t\tif usage == nil {\n"
        "\t\t\tusage = localCompleteUsage(request, output)\n"
        "\t\t} else if usage.OutputTokensMissing {\n"
        "\t\t\toutputTokens := usage.TotalTokens - usage.InputTokens - usage.ToolTokens - usage.ReasoningTokens\n"
        "\t\t\tif outputTokens < 0 {\n"
        "\t\t\t\toutputTokens = localPartsTokens(output.Visible())\n"
        "\t\t\t}\n"
        "\t\t\tusage.OutputTokens = outputTokens\n"
        "\t\t\tusage.OutputTokensMissing = false\n"
        "\t\t}\n"
        "\t\tif err := send(Event{Kind: EventUsage, Usage: usage}); err != nil {",
        "\t\tupstreamUsage := usage != nil\n"
        "\t\tif usage == nil {\n"
        "\t\t\tusage = localCompleteUsage(request, output)\n"
        "\t\t} else if usage.OutputTokensMissing {\n"
        "\t\t\toutputTokens := usage.TotalTokens - usage.InputTokens - usage.ToolTokens - usage.ReasoningTokens\n"
        "\t\t\tif outputTokens < 0 {\n"
        "\t\t\t\toutputTokens = localPartsTokens(output.Visible())\n"
        "\t\t\t}\n"
        "\t\t\tusage.OutputTokens = outputTokens\n"
        "\t\t\tusage.OutputTokensMissing = false\n"
        "\t\t}\n"
        "\t\tusageEvent := Event{Kind: EventUsage, Usage: usage}\n"
        "\t\tif upstreamUsage {\n"
        "\t\t\tusageEvent.FrameUsage = usage\n"
        "\t\t}\n"
        "\t\tif err := send(usageEvent); err != nil {",
    )

    runtime_native = (upstream / "runtime_native.go").read_text(encoding="utf-8")
    runtime_native = replace_once(
        runtime_native,
        "\tworker.runtimeMu.Lock()\n"
        "\tworker.runtime = next\n"
        "\tworker.runtimeMu.Unlock()\n"
        "\tworker.operationMu.Unlock()\n"
        "\treturn worker.retirePages(previous)",
        "\tworker.runtimeMu.Lock()\n"
        "\tworker.runtime = next\n"
        "\tworker.runtimeMu.Unlock()\n"
        "\tworker.setPhase(WorkerReady)\n"
        "\tworker.operationMu.Unlock()\n"
        "\treturn worker.retirePages(previous)",
    )

    runtime_go = (upstream / "runtime_go.go").read_text(encoding="utf-8")
    runtime_go = replace_once(
        runtime_go,
        "\tif err := runtime.open(ctx, fingerprint); err != nil {\n"
        "\t\treturn nil, err\n"
        "\t}",
        "\tif err := runtime.open(ctx, fingerprint); err != nil {\n"
        "\t\tif runtime.client != nil {\n"
        "\t\t\truntime.client.CloseIdleConnections()\n"
        "\t\t}\n"
        "\t\treturn nil, err\n"
        "\t}",
    )
    runtime_go = replace_once(
        runtime_go,
        "\t\tif response.StatusCode != http.StatusOK {\n"
        "\t\t\treturn \"\", pageDocument{}, fmt.Errorf(\"AI Studio 页面返回 HTTP %d\", response.StatusCode)\n"
        "\t\t}",
        "\t\tif response.StatusCode != http.StatusOK {\n"
        "\t\t\tif response.StatusCode == http.StatusUnauthorized {\n"
        "\t\t\t\treturn \"\", pageDocument{}, fmt.Errorf(\"%w: AI Studio 页面返回 HTTP 401\", camoufoxnative.ErrAuthenticationRequired)\n"
        "\t\t\t}\n"
        "\t\t\treturn \"\", pageDocument{}, fmt.Errorf(\"AI Studio 页面返回 HTTP %d\", response.StatusCode)\n"
        "\t\t}",
    )

    tool_contract = (upstream / "tool_contract.go").read_text(encoding="utf-8")
    tool_contract = replace_once(
        tool_contract,
        "\t\tif schema, err := compiler.Compile(resource); err == nil {\n"
        "\t\t\tcontract.schemas[declaration.Name] = schema\n"
        "\t\t}",
        "\t\tschema, err := compiler.Compile(resource)\n"
        "\t\tif err != nil {\n"
        "\t\t\treturn request, nil, fmt.Errorf(\"%w: tool %q strict schema compile failed: %v\", ErrInvalidArgument, declaration.Name, err)\n"
        "\t\t}\n"
        "\t\tcontract.schemas[declaration.Name] = schema",
    )

    proxydial_src = mag / "internal/proxydial/proxydial.go"
    proxydial = proxydial_src.read_text(encoding="utf-8")
    proxydial = replace_once(
        proxydial,
        "\tif err != nil {\n"
        "\t\treturn nil, err\n"
        "\t}\n"
        "\tsuccess := false",
        "\tif err != nil {\n"
        "\t\treturn nil, fmt.Errorf(\"proxyconnect: %w\", err)\n"
        "\t}\n"
        "\tsuccess := false",
    )
    proxydial = replace_once(
        proxydial,
        "\tif dialer.proxyURL.User != nil && dialer.proxyURL.User.Username() != \"\" {",
        "\tif dialer.proxyURL.User != nil {",
    )
    proxydial = replace_once(
        proxydial,
        "\tif err := request.Write(connection); err != nil {\n"
        "\t\treturn nil, err\n"
        "\t}\n"
        "\tresponse, err := http.ReadResponse(bufio.NewReader(connection), request)\n"
        "\tif err != nil {\n"
        "\t\treturn nil, err\n"
        "\t}\n"
        "\tif response.StatusCode != http.StatusOK {\n"
        "\t\t_ = response.Body.Close()\n"
        "\t\treturn nil, fmt.Errorf(\"代理 CONNECT 返回 %s\", response.Status)\n"
        "\t}",
        "\tif err := request.Write(connection); err != nil {\n"
        "\t\treturn nil, fmt.Errorf(\"proxyconnect: %w\", err)\n"
        "\t}\n"
        "\tresponse, err := http.ReadResponse(bufio.NewReader(connection), request)\n"
        "\tif err != nil {\n"
        "\t\treturn nil, fmt.Errorf(\"proxyconnect: %w\", err)\n"
        "\t}\n"
        "\tif response.StatusCode != http.StatusOK {\n"
        "\t\t_ = response.Body.Close()\n"
        "\t\treturn nil, fmt.Errorf(\"proxyconnect: 代理 CONNECT 返回 %s\", response.Status)\n"
        "\t}",
    )

    schema = (upstream / "schema.go").read_text(encoding="utf-8")
    schema = replace_once(schema, '\t"math"\n', '\t"math"\n\t"maps"\n')
    schema = replace_once(
        schema,
        '\t\t\t\ttypeName, err := schemaString(typeValue, "type")',
        '\t\t\t\tvar typeNames []string\n'
        '\t\t\t\tif json.Unmarshal(typeValue, &typeNames) == nil && len(typeNames) > 0 {\n'
        '\t\t\t\t\tif len(typeNames) == 1 && strings.EqualFold(typeNames[0], "null") {\n'
        '\t\t\t\t\t\tnullable = true\n'
        '\t\t\t\t\t\tcontinue\n'
        '\t\t\t\t\t}\n'
        '\t\t\t\t\tfiltered = append(filtered, variant)\n'
        '\t\t\t\t\tcontinue\n'
        '\t\t\t\t}\n'
        '\t\t\t\ttypeName, err := schemaString(typeValue, "type")',
    )
    schema = replace_once(
        schema,
        '\t\tif typed != nil && !conflictingType {',
        '\t\tvar inferredType string\n'
        '\t\tif typed != nil && !conflictingType && json.Unmarshal(typed["type"], &inferredType) == nil && inferredType != "" {',
    )
    schema = replace_once(
        schema,
        '\tbudget := maxSchemaRefExpansions\n'
        '\tresolved := resolveSchemaRefs(root, definitions, nil, &budget).(map[string]any)\n'
        '\tdelete(resolved, "$defs")\n'
        '\tdelete(resolved, "definitions")',
        '\tdelete(root, "$defs")\n'
        '\tdelete(root, "definitions")\n'
        '\tbudget := maxSchemaRefExpansions\n'
        '\tresolved := resolveSchemaRefs(root, definitions, nil, &budget).(map[string]any)',
    )
    schema = replace_once(
        schema,
        '\t\t\t\tfor key, item := range node {\n'
        '\t\t\t\t\tif key != "$ref" {\n'
        '\t\t\t\t\t\tmerged[key] = resolveSchemaRefs(item, definitions, active, budget)',
        '\t\t\t\tfor _, key := range slices.Sorted(maps.Keys(node)) {\n'
        '\t\t\t\t\tif key != "$ref" {\n'
        '\t\t\t\t\t\tmerged[key] = resolveSchemaRefs(node[key], definitions, active, budget)',
    )
    schema = replace_once(
        schema,
        '\t\tfor key, item := range node {\n'
        '\t\t\tresult[key] = resolveSchemaRefs(item, definitions, active, budget)',
        '\t\tfor _, key := range slices.Sorted(maps.Keys(node)) {\n'
        '\t\t\tresult[key] = resolveSchemaRefs(node[key], definitions, active, budget)',
    )

    replacements = {}
    for name, original, text in (
        ("generate", upstream / "generate.go", generate),
        ("schema", upstream / "schema.go", schema),
        ("runtime_native", upstream / "runtime_native.go", runtime_native),
        ("runtime_go", upstream / "runtime_go.go", runtime_go),
        ("tool_contract", upstream / "tool_contract.go", tool_contract),
        ("proxydial", proxydial_src, proxydial),
    ):
        patched = work / f"{name}-companion.go"
        patched.write_text(text, encoding="utf-8")
        replacements[str(original)] = str(patched)
    return replacements
