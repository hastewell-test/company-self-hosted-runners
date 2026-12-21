// investigation test 27, part T2: a small program with the Agent SDK.
// The program runs on the outside. It has one tool inside itself, and it
// starts Claude Code inside a container through "docker exec -i".
import { query, tool, createSdkMcpServer } from "@anthropic-ai/claude-agent-sdk";
import { spawn } from "node:child_process";
import os from "node:os";
import { z } from "zod";

const BOX = process.env.INV27_BOX;
const MARKER = process.env.INV27_MARKER; // made on the outside, never handed to the container
const PASS = (process.env.INV27_PASS_NAMES || "CLAUDE_CODE_OAUTH_TOKEN").split(",");
const short = (v, n = 400) => { const s = typeof v === "string" ? v : JSON.stringify(v); return s.length > n ? s.slice(0, n) + "..." : s; };
let calls = 0;

const getMarker = tool(
  "get_marker",
  "Returns the marker text of the outside program.",
  { reason: z.string().optional() },
  async () => {
    calls++;
    console.log(`TOOL-CALL get_marker ran in the outside program: pid=${process.pid} hostname=${os.hostname()}`);
    return { content: [{ type: "text", text: `marker=${MARKER} outside-hostname=${os.hostname()}` }] };
  }
);
const server = createSdkMcpServer({ name: "outside", version: "1.0.0", tools: [getMarker] });

function spawnInBox(o) {
  const names = Object.keys(o.env).filter((k) => o.env[k] !== undefined);
  const changed = names.filter((k) => process.env[k] !== o.env[k]);
  console.log(`SPAWN command=${o.command} cwd=${o.cwd}`);
  console.log(`SPAWN args=${short(o.args, 1500)}`);
  console.log(`SPAWN environment handed over by the SDK: ${names.length} names. Names that the SDK set or changed: ${changed.join(" ") || "(none)"}`);
  const pass = [...new Set([...PASS, ...changed.filter((k) => /^(CLAUDE|ANTHROPIC|MCP|ENABLE_|DISABLE_)/.test(k))])];
  console.log(`SPAWN names handed into the container: ${pass.join(" ")}`);
  const child = spawn(
    "docker",
    ["exec", "-i", "-u", "vscode", "-w", "/work", ...pass.flatMap((k) => ["-e", k]), BOX, "/usr/local/bin/claude", ...o.args],
    { env: { ...process.env, ...o.env }, stdio: ["pipe", "pipe", "inherit"], signal: o.signal }
  );
  child.on("exit", (code, signal) => console.log(`SPAWN the docker exec program ended: code=${code} signal=${signal}`));
  return child;
}

const prompt =
  "First use the Bash tool once to run exactly this command: hostname . Then call the tool get_marker once. Then reply with one line that holds the output of hostname and the marker text.";
let rc = 1;
try {
  for await (const m of query({
    prompt,
    options: {
      model: process.env.INV27_MODEL || "haiku",
      maxTurns: 5,
      cwd: "/work",
      pathToClaudeCodeExecutable: "/usr/local/bin/claude",
      mcpServers: { outside: server },
      allowedTools: ["Bash", "mcp__outside__get_marker"],
      spawnClaudeCodeProcess: spawnInBox,
    },
  })) {
    if (m.type === "system" && m.subtype === "init") {
      console.log(`EVENT init: version=${m.claude_code_version} model=${m.model} permissionMode=${m.permissionMode} apiKeySource=${m.apiKeySource} cwd=${m.cwd} tools=${m.tools?.length} mcp_servers=${JSON.stringify(m.mcp_servers)}`);
    } else if (m.type === "assistant") {
      for (const c of m.message.content ?? []) {
        if (c.type === "text") console.log(`EVENT assistant text: ${short(c.text)}`);
        else if (c.type === "tool_use") console.log(`EVENT assistant tool_use: ${c.name} ${short(c.input, 300)}`);
      }
    } else if (m.type === "user" && Array.isArray(m.message?.content)) {
      for (const c of m.message.content) if (c.type === "tool_result") console.log(`EVENT tool_result: is_error=${c.is_error ?? false} ${short(c.content)}`);
    } else if (m.type === "result") {
      console.log(`EVENT result: subtype=${m.subtype} is_error=${m.is_error} num_turns=${m.num_turns} duration_ms=${m.duration_ms} cost_usd=${m.total_cost_usd} denials=${short(m.permission_denials ?? [])} result=${short(m.result ?? "")}`);
      rc = m.is_error ? 1 : 0;
    } else {
      console.log(`EVENT other: ${m.type}/${m.subtype ?? ""}`);
    }
  }
} catch (e) {
  console.log(`ERROR of the program: ${short(String(e?.stack || e), 1200)}`);
}
console.log(`RESULT T2 calls of the tool that ran in the outside program: ${calls}`);
process.exit(rc);
