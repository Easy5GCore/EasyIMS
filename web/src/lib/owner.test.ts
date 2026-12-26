import { test } from 'node:test'
import assert from 'node:assert/strict'
import { READ_ONLY_PAGES, BANNER_PAGES, codeTimeLeft, isReadOnlyPage, locked, managedBy, managerUrl, showsBanner, type OwnerStatus } from './owner.ts'
import { safeNavigatePath } from './env.ts'

const owned = { owned: true, areas: ['site'], instance_id: 'x', owner: { name: 'mgr', url: '', nodes: [{ name: 'a', url: 'https://198.51.100.5', fingerprint: 'aa' }] } } as unknown as OwnerStatus

test('owner: words the badge only while owned', () => {
    assert.equal(managedBy(owned), 'Managed by EasyManager: mgr')
    assert.equal(managedBy({ ...owned, owned: false } as OwnerStatus), '')
    assert.equal(managedBy(undefined), '')
})
test('owner: opens the url, else the first node', () => {
    assert.equal(managerUrl({ url: 'https://m.example.net', nodes: [] }), 'https://m.example.net')
    assert.equal(managerUrl(owned.owner), 'https://198.51.100.5')
    assert.equal(managerUrl(undefined), '')
})
test('owner: locks only people who did not come through EasyManager', () => {
    assert.equal(locked(owned, false), true)
    assert.equal(locked(owned, true), false)
    assert.equal(locked(undefined, false), false)
})
test('owner: keeps the banner pages a superset of the read-only pages', () => {
    for (const p of READ_ONLY_PAGES) assert.ok(BANNER_PAGES.includes(p))
    assert.equal(isReadOnlyPage('/config/pcscf'), true)
    assert.equal(isReadOnlyPage('/subscribers'), false)
    assert.equal(isReadOnlyPage('/network-x'), false)
    assert.equal(showsBanner('/sms'), true)
    assert.equal(showsBanner('/trace'), false)
})
test('owner: counts a code down', () => {
    const c = { state: 'waiting' as const, expires_at: new Date(Date.now() + 5 * 60_000 + 500).toISOString() }
    assert.equal(codeTimeLeft(c, Date.now()), '5 min left')
    assert.equal(codeTimeLeft({ ...c, state: 'used' as const }, Date.now()), '')
    assert.equal(codeTimeLeft({ ...c, expires_at: new Date(Date.now() - 1000).toISOString() }, Date.now()), 'Expired')
})

test('owner: accepts only paths of this app', () => {
    assert.equal(safeNavigatePath('/config/pcscf?x=1'), '/config/pcscf?x=1')
    assert.equal(safeNavigatePath('//evil.example.net'), undefined)
    assert.equal(safeNavigatePath('https://evil.example.net'), undefined)
    assert.equal(safeNavigatePath('/a\\b'), undefined)
    assert.equal(safeNavigatePath(5), undefined)
})