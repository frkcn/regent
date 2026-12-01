-- regent for Rex: commands in the palette for your environments.
-- Written by `regent rex install`, which rewrites it: put your own changes in init.lua.
-- Remove with `regent rex uninstall`.

local REGENT = "{{REGENT}}"
local SHELL = "com.superlogical.terminal.shell"

local function regent(...)
  local r = rex.exec{ REGENT, ... }
  if not r.ok then
    local msg = (r.stderr ~= "" and r.stderr) or r.stdout or ""
    error("regent " .. table.concat({ ... }, " ") .. ": " .. msg:gsub("%s+$", ""), 0)
  end
  return r.stdout
end

local function environments()
  return rex.json.decode(regent("ls", "--json")) or {}
end

-- answer turns what rex.ui.pick or rex.ui.input returned into a string, or nil when
-- the person cancelled.
local function answer(r)
  if type(r) == "string" then return r end
  if type(r) ~= "table" or r.cancelled then return nil end
  if r.ids then return r.ids[1] end
  if r.text then return r.text end
  if r.id then return r.id end
  return r[1]
end

-- answers is answer for a pick with multiple = true: a list of ids, or nil when cancelled.
local function answers(r)
  if r == nil then return nil end
  if type(r) == "string" then return { r } end
  if type(r) ~= "table" or r.cancelled then return nil end
  if r.ids then return r.ids end
  return r
end

local function join(ids)
  if not ids or #ids == 0 then return "none" end
  return table.concat(ids, ",")
end

-- pick asks for one environment; only lists those keep(env) accepts.
local function pick(title, confirm, keep)
  local items = {}
  for _, e in ipairs(environments()) do
    if not keep or keep(e) then
      local where = e.tailscale and "tailnet" or "ssh"
      items[#items + 1] = {
        id = e.name, title = e.name, icon = "server",
        subtitle = table.concat(e.agents or {}, ", ") .. "  ·  " .. (e.profile or "") .. " · " .. where,
        detail = e.state,
      }
    end
  end
  if #items == 0 then error("no environment to choose from", 0) end
  return answer(rex.ui.pick{ title = title, confirm = confirm, items = items })
end

local function confirm(title, yes, subtitle)
  local r = answer(rex.ui.pick{ title = title, confirm = yes, items = {
    { id = "yes", title = yes, subtitle = subtitle, icon = "gear" },
    { id = "no", title = "Cancel" },
  } })
  return r == "yes"
end

local function window_of(ctx)
  local ok, d = pcall(rex.call, "session.describe_block", { session_id = ctx.session_id, block_id = ctx.block_id })
  if ok and d and d.block then return d.block.window_id end
end

-- focus gives block the focus. Rex gives focus back to where it was when the prompt
-- or palette that ran the action closes, which happens after the action ends, and
-- actions can't wait. So a small background process focuses the block again a moment
-- later, through the server's API, after that has happened.
local REX = (os.getenv("REX_BIN_DIR") or "") .. "/rex"
local function focus(ctx, block)
  if not block then return end
  local req = rex.json.encode({ session_id = ctx.session_id, block_id = block })
  pcall(rex.call, "session.focus_block", { session_id = ctx.session_id, block_id = block })
  pcall(rex.exec, { "/bin/sh", "-c",
    'r="$0"; [ -x "$r" ] || r=rex; (for d in 0.4 0.6; do sleep "$d"; "$r" api call session.focus_block "$1"; done) >/dev/null 2>&1 &',
    REX, req })
end

-- open_float runs regent with args in a floating terminal over the current window,
-- and keeps it open until enter so the result can be read.
local function open_float(ctx, label, args)
  local argv = { "/bin/sh", "-c", '"$@"; s=$?; echo; printf "Press enter to close"; read _; exit $s', "regent", REGENT }
  for _, a in ipairs(args) do argv[#argv + 1] = a end
  -- Through the login shell (not shell = "none"), so the PATH is the one your
  -- terminals have and regent finds your agents and tools.
  local window = window_of(ctx)
  local r = rex.call("session.new_layer", {
    session_id = ctx.session_id,
    window_id = window,
    bounds = { 0.08, 0.06, 0.84, 0.88 },
    focus = true,
    layout = { block = { flavor = SHELL, label = label, options = { command = argv, interactive = true } } },
  })
  focus(ctx, r and r.block_ids and r.block_ids[1])
  return r
end

local float = open_float

-- progress runs regent with args in a floating pane that only shows its output: it
-- needs no keyboard and stays open after regent ends, until you close it.
local function progress(ctx, label, args)
  local argv = { REGENT }
  for _, a in ipairs(args) do argv[#argv + 1] = a end
  local r = rex.call("session.new_layer", {
    session_id = ctx.session_id,
    window_id = window_of(ctx),
    bounds = { 0.08, 0.06, 0.84, 0.88 },
    focus = true,
    layout = { block = { flavor = SHELL, label = label, options = {
      command = argv, interactive = true, exit = { on_completion = false },
    } } },
  })
  focus(ctx, r and r.block_ids and r.block_ids[1])
  return r
end

local function running(e) return e.state == "running" end
local function stopped(e) return e.state ~= "running" end

-- New Environment asks create's open questions in Rex's own prompts (they always have
-- the keyboard, unlike a pane opened from the palette), then shows create's progress.
rex.action{ name = "regent_new", title = "Regent: New Environment", run = function(ctx)
  local c = rex.json.decode(regent("rex", "choices"))
  local name = answer(rex.ui.input{ title = "New environment", placeholder = "dev", confirm = "Next" })
  if not name or name == "" then return end
  local args = { "create", name }
  local asked = false

  -- Connection.
  local network = c.network.default
  if network == "" then
    local tailnet = { id = "tailnet", title = "Tailscale, with ssh as backup", icon = "globe",
      subtitle = "Open it from any of your devices (recommended)" }
    if not c.network.connected then
      tailnet.subtitle = "Connect regent to your tailnet first: regent tailnet setup"
    end
    network = answer(rex.ui.pick{ title = "How should Rex reach " .. name .. "?", confirm = "Next", items = {
      tailnet,
      { id = "ssh", title = "ssh only", subtitle = "From this Mac only", icon = "terminal" },
    } })
    if not network then return end
    if network == "tailnet" and not c.network.connected then
      error("regent isn't connected to your tailnet yet: run regent tailnet setup in a terminal, then try again", 0)
    end
    asked = true
  end
  args[#args + 1] = "--network=" .. network

  -- Agents.
  local agents = c.agents.default
  if agents == nil then
    local items = {}
    for _, a in ipairs(c.agents.all) do
      items[#items + 1] = { id = a.id, title = a.name, detail = a.note, icon = "package", selected = a.selected }
    end
    agents = answers(rex.ui.pick{ title = "Agents to install in " .. name, confirm = "Next", multiple = true, items = items })
    if not agents then return end
    asked = true
  end
  args[#args + 1] = "--agents=" .. join(agents)

  -- Sharing: the items for the chosen agents, plus the GitHub login.
  local shared = c.share.default
  local askedShare = false
  if shared == nil then
    local chosen = {}
    for _, id in ipairs(agents) do chosen[id] = true end
    local items = {}
    for _, it in ipairs(c.share.items) do
      if (it.agent or "") == "" or chosen[it.agent] then
        items[#items + 1] = { id = it.id, title = it.name, detail = it.note, icon = "person", selected = true }
      end
    end
    shared = answers(rex.ui.pick{ title = "Share logins with your other environments?", confirm = "Next", multiple = true, items = items })
    if not shared then return end
    askedShare = true
  end
  args[#args + 1] = "--share=" .. join(shared)

  -- The git identity every environment uses, once.
  if c.git.ask then
    local items = {}
    for _, e in ipairs(c.git.emails or {}) do
      items[#items + 1] = { id = e.id, title = e.name, subtitle = e.note, icon = "person" }
    end
    items[#items + 1] = { id = "none", title = "None", subtitle = "I'll set git up in each environment myself" }
    local email = answer(rex.ui.pick{ title = "git email for every environment", confirm = "Next", allow_other = true, items = items })
    if not email then return end
    if email == "none" then
      regent("config", "set", "git", "off")
    else
      local who = answer(rex.ui.input{ title = "git name for every environment", value = c.git.name, confirm = "Next" })
      if not who or who == "" then return end
      regent("config", "set", "git", who .. " <" .. email .. ">")
    end
  end

  -- Remember the answers, as create does.
  if asked then
    local keep = answer(rex.ui.pick{ title = "Remember these as your defaults?", confirm = "Create", items = {
      { id = "yes", title = "Yes", subtitle = "regent create won't ask again; change them with regent config" },
      { id = "no", title = "No, just this once" },
    } })
    if not keep then return end
    if keep == "yes" then
      regent("config", "set", "network", network)
      regent("config", "set", "agents", join(agents))
      if askedShare then regent("config", "set", "share", join(shared)) end
    end
  elseif askedShare then
    regent("config", "set", "share", join(shared))
  end

  return progress(ctx, "regent create " .. name, args)
end }

rex.action{ name = "regent_open", title = "Regent: Open Environment…", run = function(ctx)
  local name = pick("Open environment", "Open")
  if not name then return end
  for _, e in ipairs(environments()) do
    if e.name == name and e.state ~= "running" then regent("start", name) end
  end
  local r = rex.call("session.new_window", {
    session_id = ctx.session_id,
    window_label = name,
    layout = { block = { flavor = SHELL, label = name, options = { command = { REGENT, "ssh", name }, interactive = true } } },
  })
  focus(ctx, r and r.block_ids and r.block_ids[1])
  return r
end }

rex.action{ name = "regent_start", title = "Regent: Start Environment…", run = function()
  local name = pick("Start environment", "Start", stopped)
  if name then regent("start", name) end
end }

rex.action{ name = "regent_stop", title = "Regent: Stop Environment…", run = function()
  local name = pick("Stop environment", "Stop", running)
  if name then regent("stop", name) end
end }

rex.action{ name = "regent_reset", title = "Regent: Reset Environment…", run = function(ctx)
  local name = pick("Reset environment", "Reset")
  if not name then return end
  if confirm("Reset " .. name .. "?", "Reset " .. name, "Rebuilds its system from a fresh image; the home is kept") then
    return progress(ctx, "regent reset " .. name, { "reset", name })
  end
end }

rex.action{ name = "regent_rm", title = "Regent: Remove Environment…", run = function(ctx)
  local name = pick("Remove environment", "Remove")
  if not name then return end
  if confirm("Remove " .. name .. "?", "Remove " .. name, "Deletes its system and home; shared logins stay on this Mac") then
    return progress(ctx, "regent rm " .. name, { "rm", name, "--yes" })
  end
end }

rex.action{ name = "regent_dashboard", title = "Regent: Dashboard", run = function(ctx)
  return float(ctx, "regent", {})
end }
