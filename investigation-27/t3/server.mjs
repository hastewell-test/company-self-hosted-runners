// investigation test 27, part T3: a small tool server with an HTTP address.
// It runs on the machine of the job and offers one tool.
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { StreamableHTTPServerTransport } from "@modelcontextprotocol/sdk/server/streamableHttp.js";
import http from "node:http";
import os from "node:os";

const HOST = process.env.INV27_HOST || "127.0.0.1";
const PORT = Number(process.env.INV27_PORT || 8765);
const MARKER = process.env.INV27_MARKER;
const BEARER = process.env.INV27_BEARER; // a random test value of this job, not a secret

function build() {
  const s = new McpServer({ name: "outside-http", version: "1.0.0" });
  s.registerTool("get_marker", { description: "Returns the marker text of the outside server.", inputSchema: {} }, async () => {
    console.log(`TOOL-CALL get_marker ran in the outside server: pid=${process.pid} hostname=${os.hostname()}`);
    return { content: [{ type: "text", text: `marker=${MARKER} outside-hostname=${os.hostname()}` }] };
  });
  return s;
}

http
  .createServer(async (req, res) => {
    const auth = req.headers["authorization"];
    const ok = auth === `Bearer ${BEARER}`;
    console.log(`REQUEST ${req.method} ${req.url} from=${req.socket.remoteAddress} header-authorization=${auth ? (ok ? "right" : "wrong") : "none"}`);
    if (req.url === "/health") { res.writeHead(200).end("ok"); return; }
    if (req.url !== "/mcp") { res.writeHead(404).end(); return; }
    if (!ok) { res.writeHead(401, { "content-type": "application/json" }).end(JSON.stringify({ error: "unauthorized" })); return; }
    if (req.method !== "POST") { res.writeHead(405, { allow: "POST", "content-type": "application/json" }).end(JSON.stringify({ jsonrpc: "2.0", error: { code: -32000, message: "Method not allowed." }, id: null })); return; }
    let raw = "";
    for await (const chunk of req) raw += chunk;
    let body;
    try { body = JSON.parse(raw); } catch { res.writeHead(400).end(); return; }
    console.log(`REQUEST body: ${Array.isArray(body) ? "batch" : `method=${body.method}${body.params?.name ? " name=" + body.params.name : ""}`}`);
    try {
      const server = build();
      const transport = new StreamableHTTPServerTransport({ sessionIdGenerator: undefined });
      res.on("close", () => { transport.close(); server.close(); });
      await server.connect(transport);
      await transport.handleRequest(req, res, body);
    } catch (e) {
      console.log(`ERROR of the server: ${String(e).slice(0, 500)}`);
      if (!res.headersSent) res.writeHead(500).end();
    }
  })
  .listen(PORT, HOST, () => console.log(`LISTENING on ${HOST}:${PORT}`));
