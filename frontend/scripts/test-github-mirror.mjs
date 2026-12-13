import assert from 'node:assert/strict'
import test from 'node:test'
import { loadTestModule } from './load-test-module.mjs'

const {
  DEFAULT_GITHUB_MIRROR_URL,
  GITHUB_MIRROR_PRESETS,
  normalizeGitHubMirrorURL,
  isPresetGitHubMirrorURL,
  isValidGitHubMirrorURL,
} = await loadTestModule(`export * from './lib/githubMirror'`)

test('empty or whitespace input normalizes to default preset while staying invalid as explicit custom URL', () => {
  assert.equal(normalizeGitHubMirrorURL(''), DEFAULT_GITHUB_MIRROR_URL)
  assert.equal(normalizeGitHubMirrorURL('   '), DEFAULT_GITHUB_MIRROR_URL)
  assert.equal(isValidGitHubMirrorURL(''), false)
  assert.equal(isValidGitHubMirrorURL('   '), false)
})

test('all built-in presets validate and strip pasted github.com suffixes', () => {
  for (const preset of GITHUB_MIRROR_PRESETS) {
    assert.equal(isValidGitHubMirrorURL(preset.url), true)
    assert.equal(isPresetGitHubMirrorURL(preset.url), true)
    assert.equal(normalizeGitHubMirrorURL(`${preset.url}/https://github.com/`), preset.url)
    assert.equal(isPresetGitHubMirrorURL(`${preset.url}/https://github.com`), true)
  }
})

test('custom HTTPS prefix and {url}/{path} templates validate cleanly', () => {
  assert.equal(isValidGitHubMirrorURL('https://mirror.example.com/gh/'), true)
  assert.equal(normalizeGitHubMirrorURL('https://mirror.example.com/gh/'), 'https://mirror.example.com/gh')
  assert.equal(isPresetGitHubMirrorURL('https://mirror.example.com/gh'), false)

  assert.equal(isValidGitHubMirrorURL('https://mirror.example.com/proxy/{url}'), true)
  assert.equal(normalizeGitHubMirrorURL('https://mirror.example.com/proxy/{url}/'), 'https://mirror.example.com/proxy/{url}')
  assert.equal(isValidGitHubMirrorURL('https://mirror.example.com/gh/{path}'), true)
})

test('rejects insecure HTTP, direct GitHub hosts, credentials, query strings, and malformed templates', () => {
  for (const bad of [
    'http://gh-proxy.org',
    'https://github.com',
    'https://api.github.com',
    'https://raw.githubusercontent.com',
    'https://user:pass@mirror.example.com',
    'https://mirror.example.com?token=1',
    'https://mirror.example.com#frag',
    'https://mirror.example.com/{url}/{path}',
    'https://mirror.example.com/{other}',
    'https://{url}/github.com',
  ]) {
    assert.equal(isValidGitHubMirrorURL(bad), false, `expected invalid: ${bad}`)
  }
})
