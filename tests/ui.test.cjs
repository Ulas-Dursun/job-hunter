// node --test tests/ui.test.cjs — exercise the shipped script without a browser or network.
const { test } = require('node:test')
const assert = require('node:assert/strict')
const { readFileSync } = require('node:fs')
const vm = require('node:vm')
const html = readFileSync(__dirname + '/../web/index.html', 'utf8')
const script = readFileSync(__dirname + '/../web/app.js', 'utf8')

function dashboard() {
    const elements = new Map()
    for (const [, id] of html.matchAll(/\bid="([^"]+)"/g)) {
        elements.set(id, {classList: {toggle() {}}, setAttribute() {}})
    }
    const document = {
        addEventListener() {}, querySelectorAll: () => [],
        getElementById: id => elements.get(id)
    }
    const app = vm.createContext({
        document, URL, window: {location: {origin: 'http://localhost'}},
        console: {error() {}}, clearTimeout
    })
    vm.runInContext(script + '\nObject.assign(this, { STATE, API }); toast = () => {}', app)
    return app
}

function job(id, title = 'Junior Backend Developer', location = 'İzmir') {
    return { id, title, location, source: 'lever', company: 'Demo', match_score: 8, status: 'new' }
}

test('junior AND region AND (backend OR cloud), independent feed and board statuses', () => {
    const app = dashboard()
    const state = app.STATE
    state.rawJobs = [job('a'), job('b','Graduate Platform Engineer'), job('c','Senior Cloud Engineer'),
        {...job('d', undefined, 'Berlin'), company: 'Trendyol'}, {...job('e'), status: 'applied'}]
    const ids = () => Array.from(state.filteredJobs, item => item.id)
    for (const filter of ['junior','backend','devops','tr']) app.setCategory(filter)
    assert.deepEqual(ids(), ['a', 'b'])
    app.setViewMode('kanban')
    assert.deepEqual(ids(), ['a', 'b', 'e'])
    app.setStatus('applied')
    app.setViewMode('feed')
    assert.deepEqual(ids(), ['a', 'b'])
    app.setCategory('tr')
    app.setCategory('eu')
    assert.deepEqual(ids(), ['d'])
    app.resetFilters()
    state.search = 'izmir'
    app.applyFilters()
    assert.deepEqual(ids(), ['a','b','c'])
})

test('a late GET cannot restore an already applied job', async () => {
    const app = dashboard()
    app.STATE.rawJobs = [job('a')]
    let finish
    app.API.getJobs = () => new Promise(resolve => { finish = resolve })
    app.API.getStats = async () => ({total_jobs: 1})
    app.API.updateStatus = async () => ({status: 'applied'})
    const loading = app.load()
    await app.updateJobStatus('a','applied')
    finish({jobs:[job('a')]})
    await loading
    assert.equal(app.STATE.rawJobs[0].status, 'applied')
    assert.equal(app.STATE.filteredJobs.length, 0)
})

test('duplicate status clicks send one PATCH and a failed PATCH keeps the job visible', async () => {
    const app = dashboard()
    app.STATE.rawJobs = [job('a')]
    app.STATE.selectedJob = app.STATE.rawJobs[0]
    let calls = 0
    app.API.updateStatus = async () => { calls++; throw new Error('offline') }
    await Promise.all([app.updateJobStatus('a','applied'),app.updateJobStatus('a','applied')])
    assert.equal(calls, 1)
    assert.equal(app.STATE.filteredJobs[0].status, 'new')
    const select = app.document.getElementById('modal-status-select')
    assert.equal(select.value, 'new')
    assert.equal(select.disabled, false)
})

test('job descriptions on cards are escaped and URLs must be HTTP(S)', () => {
    const app = dashboard()
    const item = {...job('a','<strong>Example</strong>'), url: 'javascript:void(0)'}
    const card = app.renderJobCard(item)
    assert.match(card, /&lt;strong&gt;Example/)
    assert.doesNotMatch(card, /javascript:/)
    assert.equal(app.safeRawUrl('https://example.org/job'), 'https://example.org/job')
})
