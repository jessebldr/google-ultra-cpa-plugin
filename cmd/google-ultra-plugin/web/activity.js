const models = [
  ['gemini-4-carbon', '4 Carbon', 'carbon'],
  ['gemini-4-neon', '4 Neon', 'neon'],
  ['gemini-4-hydrogen', '4 Hydrogen', 'hydrogen'],
  ['gemini-3.5-flash-lite', 'Flash-Lite', 'flash'],
];

function span(text, className = '') {
  const node = document.createElement('span');
  node.className = className;
  node.textContent = text;
  return node;
}

function formatDashboard() {
  const now = Date.parse($('header').dataset.now);
  const resetFormat = lang === 'vi' ? {day: '2-digit', month: '2-digit'} : {day: 'numeric', month: 'short'};
  for (const el of document.querySelectorAll('[data-reset]')) {
    el.textContent = new Date(el.dataset.reset).toLocaleDateString(lang, resetFormat);
  }
  for (const el of document.querySelectorAll('[data-due]')) {
    const minutes = Math.ceil((Date.parse(el.dataset.due) - now) / 60000);
    const hours = Math.floor(minutes / 60);
    const time = hours >= 24
      ? `${Math.floor(hours / 24)}${t.days} ${hours % 24}${t.hours}`
      : `${hours}${t.hours} ${minutes % 60}${t.minutes}`;
    el.textContent = minutes > 0 ? t.left.replace('{time}', time) : t.expired;
  }
  for (const el of document.querySelectorAll('[data-percent]')) {
    el.textContent = percent(Number(el.dataset.percent) / 100);
  }
  for (const el of document.querySelectorAll('[data-model]')) {
    const model = models.find(([id]) => id === el.dataset.model);
    el.prepend(span(model ? model[1].replace(/^4 /, '') : t.other, model?.[2] || 'other'));
  }
  const activity = JSON.parse($('.activity').dataset.activity);
  const buttons = document.querySelectorAll('[data-window]');
  function select(id) {
    selectedWindow = id;
    buttons.forEach(button => button.setAttribute('aria-pressed', button.dataset.window === id));
    $('#period').textContent = id === '24h' ? t.activityDay : t.activityWeek;
    const stats = activity.fleet[id];
    $('#requests').textContent = stats.requests.toLocaleString(lang);
    $('#tokens').textContent = compact(stats.total_tokens);
    $('#tokens').title = stats.total_tokens.toLocaleString(lang);
    $('#hit').textContent = stats.input_tokens ? percent(stats.cached_tokens / stats.input_tokens) : '—';
    renderBars(activity.series[id], stats.requests, now);
  }
  buttons.forEach(button => button.onclick = () => select(button.dataset.window));
  select(selectedWindow);
}

function renderBars(series, requests, now) {
  const plot = $('#plot');
  const legend = $('#legend');
  plot.replaceChildren();
  legend.replaceChildren();
  if (!requests) {
    plot.append(span(t.empty, 'empty'));
    return;
  }
  const families = [...models];
  if (series.some(bucket => bucket.requests.other)) families.push(['other', t.other, 'other']);
  for (const [, name, color] of families) legend.append(span(name, color));

  const totals = series.map(bucket => Object.values(bucket.requests).reduce((a, b) => a + b, 0));
  const step = Math.ceil(Math.max(...totals) / 4);
  const max = 4 * step;
  const axis = span('', 'axis');
  for (let i = 4; i >= 0; --i) axis.append(span(compact(step * i)));
  const columns = span('', 'columns');
  const tip = span('', 'tip');
  tip.hidden = true;
  tip.setAttribute('aria-hidden', 'true');
  plot.append(axis, columns, tip);
  const hourly = selectedWindow === '24h';
  const time = {hour: '2-digit', minute: '2-digit', hourCycle: 'h23'};
  const tick = new Intl.DateTimeFormat(lang, hourly ? time : {weekday: 'short'});
  const stamp = new Intl.DateTimeFormat(lang, hourly ? time : {...time, day: 'numeric', month: 'short'});
  series.forEach((bucket, i) => {
    const start = new Date(bucket.start);
    const end = new Date(series[i + 1]?.start || now);
    const range = `${stamp.format(start)} – ${stamp.format(end)}`;
    const values = families.map(([id, name, color]) => ({name, color, count: bucket.requests[id] || 0}));
    const column = document.createElement('button');
    const stack = span('', 'stack');
    for (const {count, color} of values) {
      if (!count) continue;
      const bar = span('', color);
      bar.style.height = `${100 * count / max}%`;
      stack.append(bar);
    }
    column.append(stack, span(tick.format(hourly ? start : end), 'tick'));
    const summary = `${t.requests}: ${totals[i].toLocaleString(lang)}`;
    column.setAttribute('aria-label', [range, summary, ...values.map(v => `${v.name}: ${v.count}`)].join(', '));
    function show() {
      tip.replaceChildren(span(range), span(summary));
      for (const {name, color, count} of values) {
        const line = span(name, color);
        line.append(span(count.toLocaleString(lang)));
        tip.append(line);
      }
      tip.hidden = false;
      const x = column.getBoundingClientRect().left - plot.getBoundingClientRect().left;
      tip.style.left = `${Math.max(0, Math.min(x, plot.clientWidth - tip.offsetWidth))}px`;
    }
    column.onpointerenter = column.onfocus = column.onclick = show;
    column.onpointerleave = column.onblur = () => { tip.hidden = true; };
    column.onkeydown = event => { if (event.key === 'Escape') tip.hidden = true; };
    columns.append(column);
  });
}
