const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { test } = require('node:test');
const vm = require('node:vm');

// 直接运行仪表盘的事件处理方法，跳过 DOM 挂载和 SSE 连接。
const context = {
  Vue: { createApp: options => ({ mount: () => options }) },
  marked: { setOptions() {} },
  localStorage: { getItem: () => null },
};
const dashboard = vm.runInNewContext(readFileSync(require.resolve('./static/app.js'), 'utf8'), context);

test('interrupt sends a JSON object like other dashboard writes', async () => {
  let request;
  context.fetch = async (url, options) => { request = { url, ...options }; };
  const app = { ...dashboard.methods, streaming: true };
  await app.interrupt();
  assert.equal(request.url, '/api/interrupt');
  assert.equal(request.method, 'POST');
  assert.equal(request.headers['Content-Type'], 'application/json');
  assert.equal(request.body, '{}');
});

for (const [name, historySize, oldSize, kind, role] of [
  ['empty', 0, 1, 'reasoning_token', 'thinking'],
  ['shorter', 1, 2, 'reasoning_token', 'thinking'],
  ['same length', 1, 1, 'reasoning_token', 'thinking'],
  ['hidden', 1, 1, 'reasoning_token', null],
  ['assistant', 1, 1, 'token', 'assistant'],
]) {
  test('session_loaded: ' + name, () => {
    const app = { ...dashboard.data(), ...dashboard.methods, scrollDown() {} };
    app.applyEvent({ kind: 'show_thinking', text: 'on' });
    if (oldSize === 2) app.applyEvent({ kind: 'user_message', text: 'question' });
    app.applyEvent({ kind, text: 'old' });
    const saved = { role: 'user', content: 'saved' };
    app.applyEvent({ kind: 'session_loaded', messages: historySize ? [{ ...saved }] : [] });
    if (!role) app.applyEvent({ kind: 'show_thinking', text: 'off' });
    app.applyEvent({ kind, text: 'ne' });
    app.applyEvent({ kind, text: 'w' });
    assert.equal(app.messages.length, historySize + (role ? 1 : 0));
    if (historySize) assert.deepEqual(app.messages[0], saved);
    if (role) assert.deepEqual({ ...app.messages.at(-1) }, { role, content: 'new' });
  });
}

const questions = [{ question: 'Pick one', options: [{ label: 'A' }] }];

for (const kind of ['done', 'error', 'interrupted', 'session_loaded']) {
  test(kind + ' clears pending prompts and prevents stale submissions', async (t) => {
    const app = { ...dashboard.data(), ...dashboard.methods, scrollDown() {} };
    const posts = [];
    const originalFetch = context.fetch;
    t.after(() => { context.fetch = originalFetch; });
    context.fetch = async (url, options) => posts.push([url, JSON.parse(options.body)]);
    app.applyEvent({ kind: 'user_message', text: 'first' });
    app.applyEvent({ kind: 'queued', queued: ['next'] });
    app.applyEvent({ kind: 'review_request', requestId: 1, name: 'review' });
    app.applyEvent({ kind: 'ask_request', requestId: 2, questions });
    app.askSel[0][0] = true;
    app.askCustom[0] = 'old answer';
    app.applyEvent({ kind, text: 'Service unavailable' });

    assert.equal(app.streaming, false);
    assert.equal(app.reviewPending, null);
    assert.equal(app.askPending, null);
    assert.equal(app.askRequestId, 0);
    assert.equal(app.askSel.length, 0);
    assert.equal(app.askCustom.length, 0);
    assert.equal(app.queued.length, kind === 'done' || kind === 'error' ? 1 : 0);
    const errors = () => app.messages.filter(m => m.role === 'error');
    assert.equal(errors().length, kind === 'error' ? 1 : 0);
    if (kind === 'error') assert.equal(errors()[0].content, 'Service unavailable');
    await app.review(true);
    await app.submitAsk();
    await app.cancelAsk();
    assert.deepEqual(posts, []);

    app.applyEvent({ kind: 'user_message', text: 'second' });
    assert.equal(app.messages.at(-1).role, 'user');
    assert.equal(errors().length, kind === 'error' ? 1 : 0);
    app.applyEvent({ kind: 'ask_request', requestId: 3, questions });
    app.toggleAsk(0, 0, false);
    await app.submitAsk();
    assert.equal(posts.length, 1);
    assert.equal(posts[0][1].requestId, 3);
    app.applyEvent({ kind: 'ask_resolved' });
    assert.equal(app.askRequestId, 0);
  });
}

test('duplicate errors coalesce within a turn and stay separate across turns', () => {
  const app = { ...dashboard.data(), ...dashboard.methods, scrollDown() {} };
  for (const text of ['first', 'second']) {
    app.applyEvent({ kind: 'user_message', text });
    app.applyEvent({ kind: 'error', text: 'timeout' });
    app.applyEvent({ kind: 'error', text: 'timeout' });
  }
  assert.deepEqual(Array.from(app.messages, m => m.content), ['first', 'timeout', 'second', 'timeout']);
  app.applyEvent({ kind: 'session_loaded', messages: [] });
  assert.equal(app.messages.length, 0);
});

test('blank errors end the turn and distinct retry failures retain their original text', () => {
  const app = { ...dashboard.data(), ...dashboard.methods, scrollDown() {} };
  app.applyEvent({ kind: 'user_message', text: 'goal' });
  app.applyEvent({ kind: 'error', text: ' \n ' });
  assert.equal(app.streaming, false);
  assert.equal(app.messages.length, 1);
  for (const text of ['goal failed', ' retry failed\n', ' retry failed\n']) {
    app.applyEvent({ kind: 'error', text });
  }
  assert.deepEqual(Array.from(app.messages, m => m.content), ['goal', 'goal failed', ' retry failed\n']);
});

test('a snapshot replaces an error with the current pending review', () => {
  const app = { ...dashboard.data(), ...dashboard.methods, scrollDown() {} };
  app.applyEvent({ kind: 'error', text: 'old error' });
  app.applySnapshot({ streaming: true, reviewPending: { requestId: 4 }, askRequestId: 2 });
  assert.equal(app.messages.length, 0);
  assert.equal(app.reviewPending.requestId, 4);
  assert.equal(app.askRequestId, 0);
  app.applyEvent({ kind: 'review_resolved' });
  assert.equal(app.reviewPending, null);
  app.applySnapshot({ streaming: true, askQuestions: questions, askRequestId: 5 });
  assert.equal(app.askRequestId, 5);
  assert.equal(app.askSel[0][0], false);
  assert.equal(app.askCustom[0], '');
});

for (const reconnect of [false, true]) {
  test('show_thinking: off then on' + (reconnect ? ' with reconnect' : ''), () => {
    const app = { ...dashboard.data(), ...dashboard.methods, scrollDown() {} };
    app.applyEvent({ kind: 'show_thinking', text: 'on' });
    app.applyEvent({ kind: 'reasoning_token', text: 'old' });
    app.applyEvent({ kind: 'show_thinking', text: 'off' });
    if (reconnect) {
      app.applySnapshot({ streaming: true, showThinking: false, messages: app.messages });
    }
    app.applyEvent({ kind: 'reasoning_token', text: 'hidden' });
    app.applyEvent({ kind: 'show_thinking', text: 'on' });
    app.applyEvent({ kind: 'reasoning_token', text: 'new' });
    assert.deepEqual(Array.from(app.messages, message => ({ ...message })), [
      { role: 'thinking', content: 'old' },
      { role: 'thinking', content: 'new' },
    ]);
  });
}

test('server view limit keeps stream cursor aligned after eviction', () => {
  const app = { ...dashboard.data(), ...dashboard.methods, scrollDown() {} };
  app.applySnapshot({ viewCount: 2 });
  app.applyEvent({ kind: 'user_message', text: 'old' });
  app.applyEvent({ kind: 'user_message', text: 'new' });
  app.applyEvent({ kind: 'token', text: 'a', dropMessages: 1 });
  app.applyEvent({ kind: 'token', text: 'b' });
  assert.equal(app.messages.length, 2);
  assert.equal(app.messages[1].content, 'ab');
  app.applyEvent({ kind: 'error', text: 'local error' });
  assert.equal(app.messages.length, 2);
});
