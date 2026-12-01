import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { join } from "node:path";

const root = new URL("..", import.meta.url).pathname;
const read = (p) => readFileSync(join(root, p), "utf8");
const json = (p) => JSON.parse(read(p));
const forkVersion = read("cmd/wacli/fork_version.go").match(/const forkVersion = "([^"]+)"/)[1];

function files(dir, base = dir) {
  return readdirSync(dir).flatMap((name) => {
    const p = join(dir, name);
    return statSync(p).isDirectory() ? files(p, base) : [p.slice(base.length + 1)];
  }).sort();
}

test("the plugin's skill is an exact copy of skills/better-wa-cli", () => {
  const src = join(root, "skills/better-wa-cli");
  const dst = join(root, "plugin/skills/better-wa-cli");
  assert.deepEqual(files(dst), files(src), "run: rm -rf plugin/skills/better-wa-cli && cp -R skills/better-wa-cli plugin/skills/");
  for (const f of files(src)) {
    assert.equal(readFileSync(join(dst, f), "utf8"), readFileSync(join(src, f), "utf8"), `plugin/skills/better-wa-cli/${f} is stale`);
  }
});

test("plugin manifests carry forkVersion and one name", () => {
  for (const p of ["plugin/.claude-plugin/plugin.json", "plugin/.codex-plugin/plugin.json", "plugin/.cursor-plugin/plugin.json"]) {
    const m = json(p);
    assert.equal(m.name, "better-wa-cli", p);
    assert.equal(m.version, forkVersion, `${p} version must equal forkVersion`);
  }
  for (const p of [".claude-plugin/marketplace.json", ".cursor-plugin/marketplace.json", ".agents/plugins/marketplace.json"]) {
    const m = json(p);
    assert.equal(m.name, "better-wa-cli", p);
    assert.deepEqual(m.plugins.map((x) => x.name), ["better-wa-cli"], p);
  }
});

test("the release workflow only reacts to bwa-v tags", () => {
  const wf = read(".github/workflows/bwa-release.yml");
  assert.match(wf, /tags: \["bwa-v\*"\]/);
  assert.doesNotMatch(wf, /tags: \["v\*"\]/);
});
