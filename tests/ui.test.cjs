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
    const updates = [app.updateJobStatus('a','applied'),app.updateJobStatus('a','applied')]
    const label = app.document.getElementById('modal-status-label')
    assert.equal(label.textContent, 'Kaydediliyor…')
    assert.equal(app.document.getElementById('modal-status-select').disabled, true)
    for (const render of [app.renderJobCard, app.renderKanbanCard]) {
        assert.match(render(job('a')), /role="status"[^>]*>Kaydediliyor…/)
        assert.match(render(job('a')), /data-status-action disabled/)
        assert.doesNotMatch(render(job('b')), /Kaydediliyor…|data-status-action disabled/)
    }
    await Promise.all(updates)
    assert.equal(label.textContent, 'Durum')
    assert.doesNotMatch(app.renderJobCard(job('a')), /Kaydediliyor…|data-status-action disabled/)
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

test('exact company selection narrows search, persists across reloads, and does not imply following', () => {
    const stored = new Map()
    const open = () => {
        const app = dashboard()
        app.localStorage = {
            getItem: k => stored.get(k) ?? null,
            setItem: (k,v) => stored.set(k,v)
        }
        for (const id of ['action-filter', 'status-filter', 'age-filter', 'sort-select']) {
            const options = html.split('id="' + id + '"')[1].split('</select>')[0]
            app.document.getElementById(id).options = [...options.matchAll(/<option value="([^"]*)"/g)].map(m => ({value:m[1]}))
        }
        app.STATE.rawJobs = [
            {...job('a'), company:'Demo', skill_overlap:['Go']},
            {...job('b'), company:'Demo Labs', description:'Demo uses Go'},
            {...job('c'), company:'İzmir Teknoloji', skill_overlap:['Java']}
        ]
        app.restoreFilters()
        app.applyFilters()
        return app
    }
    let app = open()
    const ids = () => Array.from(app.STATE.filteredJobs, j => j.id)
    app.chooseCompany('Demo')
    app.chooseCompany('İzmir Teknoloji')
    assert.deepEqual(ids(), ['a','c'])
    app.STATE.search = 'Go'
    app.applyFilters()
    assert.deepEqual(ids(), ['a'])
    app.chooseCompany('Demo Labs', true)
    assert.deepEqual(ids(), ['a'])
    app = open()
    assert.deepEqual(ids(), ['a','c'])
    assert.equal(app.STATE.search, '')
    app.toggleCompanyMode()
    assert.deepEqual(ids(), ['b'])
    app = open()
    assert.deepEqual(ids(), ['b'])
    app.resetFilters()
    assert.deepEqual(ids(), ['a','b','c'])
    assert.deepEqual(Array.from(app.STATE.pinned), ['Demo Labs'])
    app.toggleCompanyMode()
    app.chooseCompany('Demo Labs', true)
    assert.equal(app.STATE.pinnedOnly, false)
    assert.deepEqual(ids(), ['a','b','c'])
})

test('company finder normalizes dotted İ, escapes employer labels and keeps search separate', () => {
    const app = dashboard()
    const el = id => app.document.getElementById(id)
    app.STATE.rawJobs = [{...job('a'), company:'İzmir "A" <svg>'}, {...job('b'), company:'Other'}]
    el('company-picker').open = true
    el('company-query').value = 'izmir'
    app.applyFilters()
    const list = el('company-list').innerHTML
    assert.match(list, /İzmir &quot;A&quot; &lt;svg&gt;/)
    assert.doesNotMatch(list, /Other|<svg>/)
    assert.equal(app.STATE.filteredJobs.length, 2)
    app.clearCompanies()
    assert.equal(el('company-query').value, '')
})

test('role filters reject incidental junior words and distinct non-backend engineering titles', () => {
    const app = dashboard()
    for (const title of ['Frontend Engineer', 'QA Engineer', 'iOS Developer', 'Junior Cloud Engineer', 'Data Engineer',
        'Engineer', 'Junior Engineer', 'Backend QA Engineer', 'Frontend Data Engineer', 'Backend Test Engineer']) {
        assert.equal(app.isBackendJob({...job(title,title), role_family:'primary'}), false, title)
    }
    for (const title of ['Junior Backend Engineer', 'Go Developer', 'Java Software Engineer']) {
        assert.equal(app.isBackendJob(job(title,title)), true, title)
    }
    for (const title of ['Associate Director', 'Senior Backend Engineer', 'Kıdemli Yazılım Mühendisi']) {
        assert.equal(app.isJuniorJob({...job(title,title), description:'Mentor recent graduates'}), false, title)
    }
    assert.equal(app.isJuniorJob(job('a','Yeni Mezun Yazılım Mühendisi')), true)
    assert.equal(app.isDevopsJob(job('b','Graduate Platform Engineer')), true)
})

test('explicit backend and data hybrids appear in both role filters', () => {
    const app = dashboard()
    app.STATE.rawJobs = [job('a','Backend & Data Engineer'),
        {...job('b','Data / Back-end Developer'), role_family:'secondary'},
        job('c','Data Engineer'), job('d'), job('e','QA Engineer')]
    const ids = () => Array.from(app.STATE.filteredJobs, j => j.id)
    app.setCategory('backend')
    assert.deepEqual(ids(), ['a','b','d'])
    app.setCategory('backend')
    app.setCategory('data')
    assert.deepEqual(ids(), ['a','b','c'])
})

test('freshness tiers preserve score and action, honor day boundaries and separate old listings from fresh scrapes', () => {
    const app = dashboard()
    const now = Date.now()
    const stamp = h => new Date(now - h * 3600000).toISOString()
    const row = (id,h,score,action='apply') => ({...job(id), ai_action:action, match_score:score, posted_at:stamp(h), scraped_at:stamp(0)})
    for (const [h, tier] of [[0,0],[23.99,0],[24,1],[71.99,1],[72,2],[167.99,2],[168,3],[-3,3]]) {
        assert.equal(app.opportunityTier(row('x',h,8),now), tier, String(h))
    }
    assert.equal(app.opportunityTier(job('unknown'),now),3)
    assert.equal(app.opportunityTier({...job('seen'),scraped_at:stamp(2)},now),0)
    app.STATE.rawJobs = [
        row('old',45*24,9.8), row('day2',44,8.2), row('today',6,7.6),
        row('today-high',12,8.4), row('watch',3,6.8,'watch'), row('skip',1,3,'skip')
    ]
    const before = JSON.stringify(app.STATE.rawJobs)
    const ids = () => Array.from(app.STATE.filteredJobs, j => j.id)
    app.applyFilters()
    assert.deepEqual(ids(), ['today-high','today','day2','watch','old'])
    app.setMaxAge('72')
    assert.deepEqual(ids(), ['today-high','today','day2','watch'])
    app.setMaxAge('')
    app.setSort('score')
    assert.equal(ids()[0], 'old')
    assert.equal(JSON.stringify(app.STATE.rawJobs), before)
})

test('future timestamps, graduate boundaries, regional shortcuts and full reset', () => {
    const app = dashboard()
    assert.equal(app.isJuniorJob(job('u','Undergraduate placement')),false)
    assert.equal(app.getEffectiveDate({posted_at:new Date(Date.now()+2*3600000).toISOString()}),null)
    app.STATE.rawJobs = [{...job('tr'),posted_at:new Date().toISOString()}, {...job('eu',undefined,'Berlin'),posted_at:new Date().toISOString()}]
    app.applyRegionView('eu')
    assert.equal(app.STATE.filteredJobs[0].id,'eu')
    app.applyRegionView('tr')
    assert.equal(app.STATE.filteredJobs[0].id,'tr')
    app.resetFilters()
    assert.equal(app.STATE.filteredJobs.length,2)
})
