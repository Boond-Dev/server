package httpapi

const adminCSS = `
:root{
  --bg:#f6f7f9;--panel:#ffffff;--panel2:#f3f5f7;--panel3:#e9edf2;
  --border:#e3e6ea;--text:#1e2023;--muted:#6b7280;--accent:#0087ea;
  --accent2:#0073c7;--danger:#d93b30;--ok:#2f9e5f;--radius:10px;
  --input:#ffffff;--overlay:rgba(16,24,40,.45);
  color-scheme:light;
}
[data-theme='night']{
  --bg:hsl(228,3%,17%);--panel:hsl(228,3%,21%);--panel2:hsl(228,3%,24%);--panel3:hsl(228,3%,27%);
  --border:hsl(228,3%,30%);--text:hsl(228,3%,90%);--muted:hsl(228,3%,62%);
  --accent:hsl(40,52%,71%);--accent2:hsl(40,52%,78%);--danger:#FF6C5D;--ok:#55c98a;
  --input:hsl(228,3%,15%);--overlay:rgba(0,0,0,.62);
  color-scheme:dark;
}
*{box-sizing:border-box}
html,body{margin:0;min-height:100%;background:var(--bg);color:var(--text);
  font:14px/1.45 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,Helvetica,Arial,sans-serif}
button,input,select,textarea{font:inherit;color:inherit}
button{cursor:pointer}
a{color:var(--accent2);text-decoration:none}
.app{display:flex;min-height:100vh}
.sidebar{width:228px;flex:0 0 228px;background:var(--panel);border-right:1px solid var(--border);box-shadow:1px 0 0 var(--border);
  padding:18px 12px;display:flex;flex-direction:column;gap:6px;position:sticky;top:0;height:100vh}
.brand{display:flex;align-items:center;gap:10px;padding:6px 10px 20px;font-weight:700;font-size:16px;letter-spacing:.2px}
.brand svg{width:26px;height:26px}
.brand small{display:block;color:var(--muted);font-size:11px;font-weight:500;letter-spacing:.6px;text-transform:uppercase}
.nav{display:flex;flex-direction:column;gap:2px}
.nav button{display:flex;align-items:center;gap:10px;width:100%;padding:10px 12px;border:0;border-radius:8px;
  background:transparent;color:var(--muted);text-align:left;font-weight:500}
.nav button:hover{background:var(--panel2);color:var(--text)}
.nav button.active{background:var(--panel3);color:var(--accent)}
.nav svg{width:17px;height:17px;opacity:.85}
.sidebar .spacer{flex:1}
.theme-toggle{background:transparent;border:0;color:var(--muted);text-align:left;padding:8px 12px;border-radius:7px;font-size:12px}
.theme-toggle:hover{background:var(--panel2);color:var(--text)}
.login .theme-toggle{display:block;width:100%;text-align:center;margin-top:10px}
.sidebar .who{color:var(--muted);font-size:12px;padding:10px 12px;border-top:1px solid var(--border)}
.main{flex:1;min-width:0;padding:22px 28px 40px}
.top{display:flex;align-items:center;justify-content:space-between;gap:16px;margin-bottom:18px}
h1{font-size:21px;margin:0;font-weight:650}
h2{font-size:15px;margin:0 0 12px}
.muted{color:var(--muted)}
.panel{background:var(--panel);border:1px solid var(--border);border-radius:var(--radius);padding:18px;margin-bottom:16px;box-shadow:0 1px 2px rgba(16,24,40,.04)}
.stats{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:10px;margin-top:14px}
.stat{background:var(--panel2);border:1px solid var(--border);border-radius:9px;padding:12px}
.stat b{display:block;font-size:22px;margin-bottom:2px}
.stat span{color:var(--muted);font-size:12px}
table{width:100%;border-collapse:collapse}
th,td{padding:9px 8px;border-bottom:1px solid var(--border);text-align:left;vertical-align:middle;font-size:12.5px}
th{color:var(--muted);font-weight:600;font-size:11px;text-transform:uppercase;letter-spacing:.4px}
tr:last-child td{border-bottom:0}
td.num{text-align:right;font-variant-numeric:tabular-nums}
td.actions{text-align:right;white-space:nowrap}
button.small{padding:5px 8px;font-size:12px;border-radius:6px}
.badge.warn{background:var(--panel3);color:var(--muted)}
.badge.bad{background:var(--panel3);color:var(--danger)}
.muted-row td{color:var(--muted)}
.backup-alert{color:var(--danger);font-size:11px;margin-top:2px}
.row{display:flex;gap:10px;align-items:center;flex-wrap:wrap}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:12px}
label.field{display:flex;flex-direction:column;gap:6px;font-size:12px;color:var(--muted)}
input,select,textarea{background:var(--input);border:1px solid var(--border);border-radius:7px;padding:9px 10px;
  color:var(--text);outline:none;min-width:0}
input:focus,select:focus,textarea:focus{border-color:var(--accent);box-shadow:0 0 0 3px rgba(0,135,234,.12);outline:none}
button.primary{background:var(--accent);border:1px solid var(--accent);color:#fff;border-radius:7px;padding:9px 14px;font-weight:600}
button.primary:hover{background:var(--accent2)}
button.ghost{background:var(--panel2);border:1px solid var(--border);color:var(--text);border-radius:7px;padding:8px 12px}
button.ghost:hover{border-color:#cfd4da;background:#f8fafc}
button.danger{background:var(--input);border:1px solid var(--danger);color:var(--danger);border-radius:7px;padding:7px 10px}
button.danger:hover{background:var(--panel2)}
table{width:100%;border-collapse:collapse}
th,td{text-align:left;padding:10px 8px;border-bottom:1px solid var(--border);vertical-align:middle}
th{font-size:11px;text-transform:uppercase;letter-spacing:.6px;color:var(--muted);font-weight:600}
tr:last-child td{border-bottom:0}
.badge{display:inline-flex;align-items:center;padding:2px 7px;border-radius:999px;background:var(--panel3);color:var(--muted);font-size:11px}
.badge.admin{background:var(--panel3);color:var(--accent)}
.badge.ok{background:var(--panel3);color:var(--ok)}
.badge.bad{background:var(--panel3);color:var(--danger)}
.empty{padding:26px;text-align:center;color:var(--muted);border:1px dashed var(--border);border-radius:8px}
.hint{font-size:12px;color:var(--muted)}
.toast{position:fixed;right:22px;bottom:22px;background:var(--panel);border:1px solid var(--border);
  padding:10px 14px;border-radius:8px;box-shadow:0 12px 32px var(--overlay);display:none;max-width:360px}
.toast.show{display:block}
.modal{position:fixed;inset:0;background:var(--overlay);display:none;align-items:center;justify-content:center;padding:20px;z-index:20}
.modal.show{display:flex}
.modal .card{background:var(--panel);border:1px solid var(--border);border-radius:12px;width:520px;max-width:100%;padding:20px}
.modal .card h2{margin-bottom:14px}
.actions{display:flex;justify-content:flex-end;gap:8px;margin-top:16px}
.setting{display:grid;grid-template-columns:minmax(220px,1fr) minmax(180px,1.3fr);gap:12px;align-items:center;
  padding:9px 0;border-bottom:1px solid var(--border)}
.setting:last-child{border-bottom:0}
.setting code{font-size:12px;color:var(--accent);background:var(--panel2);border-radius:4px;padding:1px 4px;word-break:break-all}
.login{min-height:100vh;display:flex;align-items:center;justify-content:center;padding:24px}
.login .card{width:380px;max-width:100%;background:var(--panel);border:1px solid var(--border);border-radius:14px;padding:26px;box-shadow:0 12px 32px var(--overlay)}
.login .brand{padding:0 0 18px}
.login .field{margin-bottom:12px}
.error{color:var(--danger);background:var(--panel2);border:1px solid var(--danger);padding:8px 10px;border-radius:7px;margin-bottom:12px}
[data-theme='night'] button.primary{color:#1e2023}
[data-theme='night'] .modal .card,[data-theme='night'] .login .card{box-shadow:0 12px 32px rgba(0,0,0,.45)}
@media(max-width:760px){.app{display:block}.sidebar{width:auto;height:auto;position:static;flex-direction:row;align-items:center;overflow:auto}
 .brand{padding:0 10px}.nav{flex-direction:row}.sidebar .spacer,.sidebar .who{display:none}.main{padding:16px}}
`

const adminPanelHTML = `<!doctype html>
<html lang="en" data-theme="night"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Boond Admin</title><link rel="icon" type="image/svg+xml" href="/favicon.svg"><link rel="alternate icon" href="/favicon.ico"><script>try{document.documentElement.dataset.theme=localStorage.getItem("boond-admin-theme")||"night"}catch(e){document.documentElement.dataset.theme="night"}</script><style>` + adminCSS + `</style></head>
<body>
<div class="app">
  <aside class="sidebar">
    <div class="brand"><svg viewBox="0 0 32 32" fill="none"><path d="M16 3.5c4.8 6.2 8.5 10.4 8.5 15A8.5 8.5 0 0 1 16 27a8.5 8.5 0 0 1-8.5-8.5c0-4.6 3.7-8.8 8.5-15Z" fill="#0087ea"/><path d="M16 8.5c3 4 5.3 6.9 5.3 10a5.3 5.3 0 0 1-10.6 0c0-3.1 2.3-6 5.3-10Z" fill="#7cc7ff"/></svg><div>Boond<small>Admin console</small></div></div>
    <nav class="nav">
      <button data-tab="users" class="active">Users</button>
      <button data-tab="settings">Environment</button>
      <button data-tab="backups">Backups</button>
      <button data-tab="database">Database</button>
    </nav>
    <div class="spacer"></div>
    <button class="theme-toggle" id="theme-toggle" type="button">☀︎ Light mode</button>
    <div class="who">Signed in as <strong>__ADMIN_USER__</strong></div>
    <a href="/admin/logout" style="padding:9px 12px;color:var(--muted)">Sign out</a>
  </aside>
  <main class="main">
    <div class="top"><h1 id="title">Users</h1><span class="muted" id="subtitle">Manage accounts</span></div>

    <section id="tab-users">
      <div class="panel">
        <div class="row" style="justify-content:space-between">
          <div><h2>Accounts</h2><div class="hint">Create, edit, reset passwords, grant admin, or delete users.</div></div>
          <button class="primary" id="new-user">New user</button>
        </div>
      </div>
      <div class="panel"><div id="users-table"></div></div>
    </section>

    <section id="tab-settings" hidden>
      <div class="panel">
        <h2>Environment overrides</h2>
        <div class="hint">Saved values override <code>.env</code> after the server restarts. Database URL and secrets used to reach the database cannot be changed here.</div>
      </div>
      <div class="panel"><div id="settings-list"></div>
        <div class="actions"><button class="primary" id="save-settings">Save and restart later</button></div>
      </div>
    </section>

    <section id="tab-backups" hidden>
      <div class="panel">
        <div class="row" style="justify-content:space-between;align-items:flex-start">
          <div><h2>Backup manager</h2><div class="hint">Coverage per user, backup history, batch operations, and immediate backups.</div></div>
          <div class="row">
            <button class="ghost" id="refresh-backups">Refresh</button>
            <button class="primary" id="backup-all">Back up all users</button>
          </div>
        </div>
        <div id="backup-stats" class="stats"></div>
      </div>
      <div class="panel">
        <div class="row" style="justify-content:space-between">
          <div><h2>Users</h2><div class="hint">Current bookmark count vs. the latest backup. Zero or stale backups are highlighted.</div></div>
          <div class="row">
            <input id="backup-filter" placeholder="Filter users or status" style="min-width:220px">
            <select id="backup-status-filter"><option value="">All statuses</option><option value="ready">Ready</option><option value="queued">Queued</option><option value="failed">Failed</option></select>
            <button class="ghost" id="backup-selected-users" disabled>Back up selected</button>
          </div>
        </div>
        <div id="backup-users"></div>
      </div>
      <div class="panel">
        <div class="row" style="justify-content:space-between">
          <div><h2>Backup history</h2><div class="hint" id="backup-selection-hint">Select backups for batch actions.</div></div>
          <div class="row">
            <button class="danger" id="delete-selected" disabled>Delete selected</button>
          </div>
        </div>
        <div id="backups-table"></div>
      </div>
    </section>

    <section id="tab-database" hidden>
      <div class="panel">
        <h2>PostgreSQL dump</h2>
        <div class="hint">Runs <code>pg_dump</code> with the configured database URL. The archive may contain personal data; store it safely.</div>
        <div class="actions" style="justify-content:flex-start"><button class="primary" id="dump-db">Download SQL dump</button></div>
      </div>
    </section>
  </main>
</div>

<div class="modal" id="user-modal"><div class="card">
  <h2 id="modal-title">New user</h2>
  <div class="grid">
    <label class="field">Username<input id="u-name" autocomplete="off"></label>
    <label class="field">Email<input id="u-email" type="email" autocomplete="off"></label>
    <label class="field">Full name<input id="u-full" autocomplete="off"></label>
    <label class="field">Password<input id="u-password" type="password" autocomplete="new-password"><span class="hint">Leave blank on edit to keep it.</span></label>
  </div>
  <label class="row" style="margin-top:12px"><input id="u-admin" type="checkbox" style="width:auto"> Administrator</label>
  <div class="actions"><button class="ghost" id="cancel-user">Cancel</button><button class="primary" id="save-user">Save</button></div>
</div></div>

<div class="toast" id="toast"></div>
<script>
(function(){
  var state={tab:'users',users:[],settings:[],backups:[],backupUsers:[],backupTotals:{},selected:{},selectedUsers:{},editing:null};
  var $=function(id){return document.getElementById(id)};
  function syncTheme(){var dark=document.documentElement.dataset.theme==='night';var b=$('theme-toggle');if(b)b.textContent=dark?'☀︎ Light mode':'☾ Dark mode'}
  syncTheme();
  if($('theme-toggle'))$('theme-toggle').onclick=function(){var next=document.documentElement.dataset.theme==='night'?'day':'night';document.documentElement.dataset.theme=next;try{localStorage.setItem('boond-admin-theme',next)}catch(e){};syncTheme()};
  function toast(msg,bad){var t=$('toast');t.textContent=msg;t.className='toast show';t.style.borderColor=bad?'#5b2b2b':'#2f5d3a';setTimeout(function(){t.className='toast'},3200)}
  function api(method,path,body){return fetch('/admin/api/'+path,{method:method,headers:{'Content-Type':'application/json'},credentials:'same-origin',body:body?JSON.stringify(body):undefined}).then(function(r){return r.text().then(function(t){var d={};try{d=JSON.parse(t)}catch(e){d={errorMessage:t}}if(!r.ok)throw new Error(d.errorMessage||d.error||('HTTP '+r.status));return d})})}
  function esc(v){return v==null?'':String(v)}
  function cell(row,text){var td=document.createElement('td');td.textContent=esc(text);row.appendChild(td);return td}
  function showTab(name){state.tab=name;document.querySelectorAll('.nav button').forEach(function(b){b.classList.toggle('active',b.dataset.tab===name)});['users','settings','backups','database'].forEach(function(n){$('tab-'+n).hidden=n!==name});$('title').textContent={users:'Users',settings:'Environment',backups:'Backups',database:'Database'}[name];$('subtitle').textContent={users:'Manage accounts',settings:'Persisted overrides',backups:'Archives and S3',database:'Maintenance'}[name];if(name==='settings')loadSettings();if(name==='backups')loadBackups()}
  document.querySelectorAll('.nav button').forEach(function(b){b.onclick=function(){showTab(b.dataset.tab)}});
  function loadUsers(){api('GET','users').then(function(d){state.users=d.items||[];var box=$('users-table');box.innerHTML='';if(!state.users.length){box.innerHTML='<div class="empty">No users yet.</div>';return}var t=document.createElement('table');var head=document.createElement('tr');['Username','Email','Name','Role','Status','2FA','Sessions',''].forEach(function(h){var th=document.createElement('th');th.textContent=h;head.appendChild(th)});t.appendChild(head);state.users.forEach(function(u){var tr=document.createElement('tr');cell(tr,u.name);cell(tr,u.email);cell(tr,u.fullName);var role=document.createElement('td');var b=document.createElement('span');b.className='badge '+(u.admin?'admin':'');b.textContent=u.admin?'admin':'user';role.appendChild(b);tr.appendChild(role);var st=document.createElement('td');var s=document.createElement('span');s.className='badge '+(u.emailConfirmed?'ok':'bad');s.textContent=u.emailConfirmed?'confirmed':'pending';st.appendChild(s);tr.appendChild(st);
var tfa=document.createElement('td');var tb=document.createElement('span');tb.className='badge '+(u.tfaEnabled?'ok':'warn');tb.textContent=u.tfaEnabled?'on':'off';tfa.appendChild(tb);tr.appendChild(tfa);
var ses=document.createElement('td');ses.className='num';ses.textContent=u.activeSessions||0;tr.appendChild(ses);var td=document.createElement('td');td.style.textAlign='right';var e=document.createElement('button');e.className='ghost';e.textContent='Edit';e.onclick=function(){editUser(u)};td.appendChild(e);
var tr2=document.createElement('button');tr2.className='ghost';tr2.style.marginLeft='6px';tr2.textContent='Reset 2FA';tr2.disabled=!u.tfaEnabled;if(!u.tfaEnabled)tr2.title='2FA is not enabled';tr2.onclick=function(){resetTfa(u)};td.appendChild(tr2);
var rv=document.createElement('button');rv.className='ghost';rv.style.marginLeft='6px';rv.textContent='Sign out';rv.disabled=!u.activeSessions;rv.title='Revoke every session and OAuth token';rv.onclick=function(){revokeSessions(u)};td.appendChild(rv);var x=document.createElement('button');x.className='danger';x.textContent='Delete';x.style.marginLeft='6px';x.onclick=function(){delUser(u)};td.appendChild(x);tr.appendChild(td);t.appendChild(tr)});box.appendChild(t)}).catch(function(e){toast(e.message,true)})}
  function editUser(u){state.editing=u||null;$('modal-title').textContent=u?'Edit user':'New user';$('u-name').value=u?u.name:'';$('u-email').value=u?u.email:'';$('u-full').value=u?u.fullName:'';$('u-password').value='';$('u-admin').checked=!!(u&&u.admin);$('user-modal').classList.add('show')}
  $('new-user').onclick=function(){editUser(null)};$('cancel-user').onclick=function(){$('user-modal').classList.remove('show')};
  $('save-user').onclick=function(){var body={name:$('u-name').value,email:$('u-email').value,fullName:$('u-full').value,password:$('u-password').value,admin:$('u-admin').checked};var p=state.editing?api('PUT','users/'+state.editing.id,body):api('POST','users',body);p.then(function(){$('user-modal').classList.remove('show');toast('User saved');loadUsers()}).catch(function(e){toast(e.message,true)})}
  function resetTfa(u){if(!confirm('Reset 2FA for '+u.name+'? Their authenticator and recovery codes stop working immediately.'))return;api('POST','users/'+u.id+'/tfa-reset').then(function(){toast('2FA reset for '+u.name);loadUsers()}).catch(function(e){toast(e.message,true)})}
  function revokeSessions(u){if(!confirm('Sign '+u.name+' out everywhere? Every browser session and OAuth token is revoked.'))return;api('POST','users/'+u.id+'/revoke-sessions').then(function(d){toast('Signed out '+(d.oauthTokens||0)+' OAuth token(s) and all sessions');loadUsers()}).catch(function(e){toast(e.message,true)})}
  function delUser(u){if(!confirm('Delete '+u.name+'? This revokes access and schedules account purge.'))return;api('DELETE','users/'+u.id).then(function(){toast('User deleted');loadUsers()}).catch(function(e){toast(e.message,true)})}
  function loadSettings(){api('GET','settings').then(function(d){state.settings=d.items||[];var box=$('settings-list');box.innerHTML='';state.settings.forEach(function(it){var row=document.createElement('div');row.className='setting';var left=document.createElement('div');left.innerHTML='<code></code>';left.querySelector('code').textContent=it.key;if(it.overridden){var b=document.createElement('span');b.className='badge admin';b.textContent=' overridden';left.appendChild(b)}var input=document.createElement('input');input.dataset.key=it.key;input.dataset.initial=it.secret?'':(it.value||'');input.dataset.secret=it.secret?'1':'';input.value=it.value||'';if(it.secret)input.type='password';input.placeholder=it.secret?(it.overridden?'stored (leave blank to keep)':'not set'):'';row.appendChild(left);row.appendChild(input);box.appendChild(row)})}).catch(function(e){toast(e.message,true)})}
  $('save-settings').onclick=function(){var body={};document.querySelectorAll('#settings-list input').forEach(function(i){if(i.dataset.secret&&i.value==='')return;if(!i.dataset.secret&&i.value===i.dataset.initial)return;body[i.dataset.key]=i.value});api('PUT','settings',body).then(function(d){toast(d.restartRequired?'Saved. Restart the server to apply.':'Saved')}).catch(function(e){toast(e.message,true)})};
  function fmtBytes(n){n=Number(n)||0;if(n<1024)return n+' B';if(n<1048576)return Math.round(n/1024)+' KB';if(n<1073741824)return (n/1048576).toFixed(1)+' MB';return (n/1073741824).toFixed(1)+' GB'}
  function fmtDate(v){if(!v)return '—';try{return new Date(v).toLocaleString()}catch(e){return String(v)}}
  function ago(v){if(!v)return '—';var ms=Date.now()-new Date(v).getTime();var m=Math.floor(ms/60000);if(m<1)return 'just now';if(m<60)return m+'m ago';var h=Math.floor(m/60);if(h<24)return h+'h ago';return Math.floor(h/24)+'d ago'}
  function addStat(label,value){var d=document.createElement('div');d.className='stat';var b=document.createElement('b');b.textContent=value;var s=document.createElement('span');s.textContent=label;d.appendChild(b);d.appendChild(s);return d}
  function statusBadge(status){var b=document.createElement('span');b.className='badge '+(status==='ready'?'ok':status==='failed'?'bad':'warn');b.textContent=status||'unknown';return b}
  function renderBackupStats(){var box=$('backup-stats');if(!box)return;box.innerHTML='';var items=state.backups||[];var ready=items.filter(function(b){return b.status==='ready'}).length;var failed=items.filter(function(b){return b.status==='failed'}).length;var size=(state.backupTotals&&state.backupTotals.size)||0;var users=(state.backupUsers||[]).length;var current=(state.backupUsers||[]).reduce(function(n,u){return n+(Number(u.currentItems)||0)},0);[['Backups',items.length],['Ready',ready],['Failed',failed],['Storage',fmtBytes(size)],['Users',users],['Bookmarks',current]].forEach(function(x){box.appendChild(addStat(x[0],x[1]))})}
  function filteredBackups(){var q=($('backup-filter')&&$('backup-filter').value||'').toLowerCase();var st=$('backup-status-filter')&&$('backup-status-filter').value||'';return (state.backups||[]).filter(function(b){if(st&&b.status!==st)return false;if(!q)return true;return (b.username+' '+b.email+' '+b.status+' '+(b.id||'')).toLowerCase().indexOf(q)>=0})}
  function latestForUser(id){var rows=(state.backups||[]).filter(function(b){return b.userId===id&&b.status==='ready'});return rows.length?rows[0]:null}
  function renderBackupUsers(){var box=$('backup-users');if(!box)return;box.innerHTML='';var users=(state.backupUsers||[]).filter(function(u){var q=($('backup-filter')&&$('backup-filter').value||'').toLowerCase();return !q||(u.username+' '+u.email).toLowerCase().indexOf(q)>=0});if(!users.length){box.innerHTML='<div class="empty">No users match.</div>';return}var t=document.createElement('table');var h=document.createElement('tr');['','User','Current bookmarks','Backups','Latest backup','Storage',''].forEach(function(x){var th=document.createElement('th');th.textContent=x;h.appendChild(th)});t.appendChild(h);users.forEach(function(u){var tr=document.createElement('tr');var uc=document.createElement('td');var ub=document.createElement('input');ub.type='checkbox';ub.checked=!!state.selectedUsers[u.userId];ub.onchange=function(){if(ub.checked)state.selectedUsers[u.userId]=true;else delete state.selectedUsers[u.userId];updateSelection()};uc.appendChild(ub);tr.appendChild(uc);cell(tr,u.username);cell(tr,u.currentItems);cell(tr,(u.readyCount||0)+' ready / '+(u.backupCount||0)+' total');cell(tr,u.latest?fmtDate(u.latest)+' ('+ago(u.latest)+')':'Never');cell(tr,fmtBytes(u.totalSize));var td=document.createElement('td');td.className='actions';var btn=document.createElement('button');btn.className='small primary';btn.textContent='Back up now';btn.onclick=function(){btn.disabled=true;api('POST','backups',{userId:u.userId}).then(function(){toast('Backup queued for '+u.username);setTimeout(loadBackups,800)}).catch(function(e){toast(e.message,true);btn.disabled=false})};td.appendChild(btn);tr.appendChild(td);if((u.currentItems||0)>0&&(!u.readyCount||!u.latest)){var warn=document.createElement('div');warn.className='backup-alert';warn.textContent='No ready backup for current data';tr.children[1].appendChild(warn)}t.appendChild(tr)});box.appendChild(t)}
  function renderBackupTable(){var box=$('backups-table');if(!box)return;box.innerHTML='';var rows=filteredBackups();if(!rows.length){box.innerHTML='<div class="empty">No backups match.</div>';return}var t=document.createElement('table');var h=document.createElement('tr');['','User','Created','Age','Status','Items','Collections','Highlights','Size','Destination','Error',''].forEach(function(x){var th=document.createElement('th');th.textContent=x;h.appendChild(th)});t.appendChild(h);rows.forEach(function(b){var tr=document.createElement('tr');var c=document.createElement('td');var cb=document.createElement('input');cb.type='checkbox';cb.checked=!!state.selected[b.id];cb.onchange=function(){if(cb.checked)state.selected[b.id]=true;else delete state.selected[b.id];updateSelection()};c.appendChild(cb);tr.appendChild(c);cell(tr,b.username);cell(tr,fmtDate(b.created));cell(tr,ago(b.created));var st=document.createElement('td');st.appendChild(statusBadge(b.status));tr.appendChild(st);cell(tr,b.items);cell(tr,b.collections);cell(tr,b.highlights);cell(tr,fmtBytes(b.size));cell(tr,b.destination||'local');cell(tr,b.remoteError||b.error||'');var td=document.createElement('td');td.className='actions';if(b.status==='ready'){var a=document.createElement('a');a.className='small ghost';a.href='/admin/api/backups/'+encodeURIComponent(b.id)+'/download';a.textContent='Download';a.style.padding='5px 8px';td.appendChild(a)}var retry=document.createElement('button');retry.className='small';retry.style.marginLeft='4px';retry.textContent='Back up user';retry.onclick=function(){retry.disabled=true;api('POST','backups',{userId:b.userId}).then(function(){toast('Backup queued');setTimeout(loadBackups,800)}).catch(function(e){toast(e.message,true);retry.disabled=false})};td.appendChild(retry);var del=document.createElement('button');del.className='small danger';del.style.marginLeft='4px';del.textContent='Delete';del.onclick=function(){if(!confirm('Delete backup '+b.id+'?'))return;api('DELETE','backups/'+encodeURIComponent(b.id)).then(function(){delete state.selected[b.id];toast('Backup deleted');loadBackups()}).catch(function(e){toast(e.message,true)})};td.appendChild(del);tr.appendChild(td);t.appendChild(tr)});box.appendChild(t);updateSelection()}
  function updateSelection(){var n=Object.keys(state.selected).length;var un=Object.keys(state.selectedUsers).length;$('backup-selection-hint').textContent=n?n+' backup(s) selected':'Select backups for batch actions.';$('delete-selected').disabled=!n;$('backup-selected-users').disabled=!un;$('backup-selected-users').textContent=un?'Back up '+un+' selected':'Back up selected'}
  function loadBackups(){api('GET','backups').then(function(d){state.backups=d.items||[];state.backupUsers=d.users||[];state.backupTotals=d.totals||{};state.selected=state.selected||{};renderBackupStats();renderBackupUsers();renderBackupTable()}).catch(function(e){toast(e.message,true)})}
  if($('backup-filter'))$('backup-filter').oninput=function(){renderBackupUsers();renderBackupTable()};
  if($('backup-status-filter'))$('backup-status-filter').onchange=function(){renderBackupTable()};
  if($('backup-selected-users'))$('backup-selected-users').onclick=function(){var ids=Object.keys(state.selectedUsers).map(Number);if(!ids.length)return;var b=this;b.disabled=true;api('POST','backups',{userIds:ids}).then(function(d){toast('Queued '+(d.jobs||[]).length+' backup(s)');setTimeout(loadBackups,1000)}).catch(function(e){toast(e.message,true)}).then(function(){b.disabled=false})};
  if($('backup-all'))$('backup-all').onclick=function(){if(!confirm('Queue a backup for every active user?'))return;var b=this;b.disabled=true;api('POST','backups',{all:true}).then(function(d){toast('Queued '+(d.jobs||[]).length+' backup(s)');setTimeout(loadBackups,1000)}).catch(function(e){toast(e.message,true)}).then(function(){b.disabled=false})};
  if($('delete-selected'))$('delete-selected').onclick=function(){var ids=Object.keys(state.selected);if(!ids.length||!confirm('Delete '+ids.length+' selected backup(s)?'))return;api('DELETE','backups',{ids:ids}).then(function(d){toast('Deleted '+(d.deleted||0)+' backup(s)');state.selected={};loadBackups()}).catch(function(e){toast(e.message,true)})};
  $('dump-db').onclick=function(){window.location='/admin/api/dump'};
  loadUsers();
})();
</script>
</body></html>`

const adminLoginHTML = `<!doctype html>
<html lang="en" data-theme="night"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Boond Admin — Sign in</title><link rel="icon" type="image/svg+xml" href="/favicon.svg"><link rel="alternate icon" href="/favicon.ico"><script>try{document.documentElement.dataset.theme=localStorage.getItem("boond-admin-theme")||"night"}catch(e){document.documentElement.dataset.theme="night"}</script><style>` + adminCSS + `</style></head>
<body><div class="login"><div class="card">
  <div class="brand"><svg viewBox="0 0 32 32" fill="none"><path d="M16 3.5c4.8 6.2 8.5 10.4 8.5 15A8.5 8.5 0 0 1 16 27a8.5 8.5 0 0 1-8.5-8.5c0-4.6 3.7-8.8 8.5-15Z" fill="#0087ea"/><path d="M16 8.5c3 4 5.3 6.9 5.3 10a5.3 5.3 0 0 1-10.6 0c0-3.1 2.3-6 5.3-10Z" fill="#7cc7ff"/></svg><div>Boond<small>Admin console</small></div></div>
  <div id="err" class="error" style="display:none">Invalid administrator credentials.</div>
  <form method="post" action="/admin/login">
    <label class="field">Username or email<input name="email" autocomplete="username" autofocus required></label>
    <label class="field">Password<input name="password" type="password" autocomplete="current-password" required></label>
    <button class="primary" type="submit" style="width:100%;margin-top:14px">Sign in</button>
  </form>
  <button class="theme-toggle" id="theme-toggle" type="button">☀︎ Light mode</button>
</div></div>
<script>(function(){var t=document.getElementById("theme-toggle");if(t){function s(){var d=document.documentElement.dataset.theme==="night";t.textContent=d?"☀︎ Light mode":"☾ Dark mode"}s();t.onclick=function(){var n=document.documentElement.dataset.theme==="night"?"day":"night";document.documentElement.dataset.theme=n;try{localStorage.setItem("boond-admin-theme",n)}catch(e){}s()}}})();</script>
<script>(function(){var q=new URLSearchParams(location.search),e=q.get('error');if(!e)return;var el=document.getElementById('err');if(e==='notadmin')el.textContent='That session is not an administrator. Sign in with an admin account.';else if(e==='tfa')el.textContent='This admin has 2FA enabled. Sign in through the main app first, then open /admin.';el.style.display='block'})();</script>
</body></html>`
