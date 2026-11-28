import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import { mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import test from "node:test"
import { Script } from "node:vm"

const workflows = new URL("../../.github/workflows/", import.meta.url)
const deploy = readFileSync(new URL("deploy-prod.yml", workflows), "utf8")

function jobCondition(job) {
  const [, body] = deploy.match(new RegExp(`^  ${job}:\\n((?: {4}.*\\n)+)`, "m"))
  const [, expression] = body.match(/^    if: >-\n((?: {6}.*\n)+)/m)
  // These job conditions use operators shared by Actions expressions and JavaScript.
  return new Script(expression)
}

const publicationCondition = jobCondition("publication")
const deployCondition = jobCondition("deploy")
const master = { repository: "r59q/forge-tools", ref: "refs/heads/master" }

function canDeploy(github, result, published, isCancelled = false) {
  const needs = { publication: { result, outputs: { published } } }
  return deployCondition.runInNewContext({ github, needs, cancelled: () => isCancelled })
}

test("dispatch deploys only the upstream master branch and skips the publication check", () => {
  assert.match(deploy, /^on:\n  workflow_dispatch:\n/m)
  assert.match(deploy, /^  deploy:\n    needs: publication$/m)
  const github = { ...master, event_name: "workflow_dispatch" }
  for (const [context, expected] of [
    [github, true],
    [{ ...github, ref: "refs/heads/feature" }, false],
    [{ ...github, ref: "refs/tags/master" }, false],
    [{ ...github, repository: "fork/forge-tools" }, false],
  ]) {
    assert.equal(publicationCondition.runInNewContext({ github: context }), false)
    assert.equal(canDeploy(context, "skipped"), expected)
  }
  assert.equal(canDeploy(github, "skipped", undefined, true), false)
})

test("checks the exact ref before checkout and rollout", () => {
  const [, command] = deploy.match(/^    steps:\n(?:      # .*\n)*      - name: Require exact production ref\n        run: (.+)$/m)
  for (const [ref, status] of [[master.ref, 0], ["refs/heads/Master", 1]]) {
    assert.equal(spawnSync("bash", ["-c", command], { env: { GITHUB_REF: ref } }).status, status)
  }
})

test("automatic deploy requires an eligible publisher and a successful publication check", () => {
  const workflow_run = {
    head_repository: { full_name: master.repository }, head_branch: "master",
    conclusion: "success", event: "push",
  }
  const github = { ...master, event_name: "workflow_run", event: { workflow_run } }
  assert.equal(publicationCondition.runInNewContext({ github }), true)
  for (const [overrides, expected] of [
    [{ event: "workflow_dispatch" }, true],
    [{ event: "pull_request" }, false],
    [{ head_branch: "feature" }, false],
    [{ head_repository: { full_name: "fork/forge-tools" } }, false],
    [{ conclusion: "failure" }, false],
  ]) {
    const context = { ...github, event: { workflow_run: { ...workflow_run, ...overrides } } }
    assert.equal(publicationCondition.runInNewContext({ github: context }), expected)
  }
  for (const [result, published, expected] of [
    ["success", "true", true],
    ["success", "false", false],
    ["success", undefined, false],
    ["failure", "true", false],
    ["skipped", undefined, false],
  ]) {
    assert.equal(canDeploy(github, result, published), expected)
  }
  assert.equal(canDeploy({ ...github, event_name: "push" }, "success", "true"), false)
})

test("production images and trigger list cover every image publisher", () => {
  const publishers = readdirSync(workflows).filter(file => file.endsWith(".yml"))
    .map(file => readFileSync(new URL(file, workflows), "utf8"))
    .filter(workflow => /^      push: true$/m.test(workflow))
  const workflowsExpected = publishers.map(workflow => workflow.match(/^name: (.*)$/m)[1])
  const imagesExpected = publishers.map(workflow => workflow.match(/^      image: (.*)$/m)[1])
  const compose = readFileSync(new URL("./compose.yaml", import.meta.url), "utf8")
  const triggers = [...deploy.matchAll(/^      - ([\w-]+)$/gm)].map(match => match[1])
  const images = [...compose.matchAll(/^    image: ghcr\.io\/r59q\/([\w-]+):latest$/gm)].map(match => match[1])
  assert.deepEqual(triggers.sort(), workflowsExpected.sort())
  assert.deepEqual(images.sort(), imagesExpected.sort())
})

function page(job, step, name = "Confirm production image push") {
  return { jobs: [{ conclusion: job, steps: [{ name, conclusion: step }] }] }
}

test("requires successful push confirmation from the completed attempt", t => {
  const script = deploy.match(/^        run: \|\n((?: {10}.*\n)+)/m)[1].replace(/^ {10}/gm, "")
  const directory = mkdtempSync(join(tmpdir(), "forge-publication-test-"))
  t.after(() => rmSync(directory, { recursive: true, force: true }))
  const output = join(directory, "output")
  writeFileSync(join(directory, "gh"), `#!/usr/bin/env bash
[[ "$*" == 'api --paginate repos/r59q/forge-tools/actions/runs/42/attempts/2/jobs' ]] || exit 2
[[ -n $JOBS ]] || exit 1
printf '%s\n' "$JOBS"
`, { mode: 0o700 })
  const invoke = (...pages) => {
    writeFileSync(output, "")
    return spawnSync("bash", ["-e", "-c", script], {
      env: {
        ...process.env, PATH: `${directory}:${process.env.PATH}`,
        GITHUB_REPOSITORY: "r59q/forge-tools", GITHUB_OUTPUT: output, RUN_ID: "42", ATTEMPT: "2",
        JOBS: pages.map(record => JSON.stringify(record)).join("\n"),
      },
      encoding: "utf8",
    })
  }
  for (const [expected, pages] of [
    [true, [{ jobs: [] }, page("success", "success")]],
    [false, [page("success", "skipped")]],
    [false, [page("success", "failure")]],
    [false, [page("failure", "success")]],
    [false, [page("success", "success", "Build without pushing")]],
    [false, [{ jobs: [] }]],
  ]) {
    assert.equal(invoke(...pages).status, 0)
    assert.equal(readFileSync(output, "utf8"), `published=${expected}\n`)
  }
  assert.notEqual(invoke().status, 0)
  assert.equal(readFileSync(output, "utf8"), "")
})
