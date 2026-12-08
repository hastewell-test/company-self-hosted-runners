"use strict";

const { spawn } = require("node:child_process");
const path = require("node:path");

function runShellScript(scriptName, environment = {}) {
  const script = spawn("bash", [path.join(__dirname, scriptName)], {
    stdio: "inherit",
    detached: true,
    env: { ...process.env, ...environment },
  });
  let scriptHasEnded = false;
  for (const signal of ["SIGINT", "SIGTERM"]) {
    process.on(signal, () => {
      if (scriptHasEnded || script.pid === undefined) {
        return;
      }
      try {
        process.kill(-script.pid, signal);
      } catch (error) {
        console.error(`Could not pass ${signal} on to ${scriptName}, because ${error.message}`);
      }
    });
  }
  script.on("error", (error) => {
    console.error(`Could not run ${scriptName}, because ${error.message}`);
    process.exitCode = 1;
  });
  script.on("exit", (exitCode) => {
    scriptHasEnded = true;
    process.exitCode = exitCode ?? 1;
  });
}

function startSandbox() {
  runShellScript("start-sandbox-of-job.sh", {
    SANDBOX_NAME: process.env["INPUT_NAME"],
    COMPOSE_OVERRIDE_CONTENT: process.env["INPUT_COMPOSE-OVERRIDE-CONTENT"],
    KEEP_IMAGES: process.env["INPUT_KEEP-IMAGES"],
  });
}

if (require.main === module) {
  startSandbox();
}

module.exports = { runShellScript };
