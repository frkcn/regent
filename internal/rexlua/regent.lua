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

-- focus gives block the focus.
local function focus(ctx, block)
  if not block then return end
  pcall(rex.call, "session.focus_block", { session_id = ctx.session_id, block_id = block })
end

-- progress runs regent with args in a new tab that only shows its output: it needs no
-- keyboard and stays open after regent ends, until you close it.
local function progress(ctx, label, args)
  -- REGENT_NOTICE: regent shows its result in a Rex prompt only when the command center
  -- started it; typed in a pane, the pane shows it.
  local argv = { "/usr/bin/env", "REGENT_NOTICE=1", REGENT }
  for _, a in ipairs(args) do argv[#argv + 1] = a end
  local r = rex.call("session.new_window", {
    session_id = ctx.session_id,
    window_label = label,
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
  -- The kind of environment.
  local kinds = {}
  for _, p in ipairs(c.profiles or {}) do
    kinds[#kinds + 1] = { id = p.id, title = p.id, subtitle = p.name, detail = p.note,
      icon = p.id == "linux" and "terminal" or "code" }
  end
  local profile = "linux"
  if #kinds > 1 then
    profile = answer(rex.ui.pick{ title = "What kind of environment is " .. name .. "?", confirm = "Next", items = kinds })
    if not profile then return end
  end
  local args = { "create", name, "--profile=" .. profile }
  local asked = false

  -- A Linux desktop (Xfce, Chromium), opened with Regent: Open Desktop….
  local desktop = profile ~= "linux" and "no" or answer(rex.ui.pick{ title = "Add a Linux desktop to " .. name .. "?", confirm = "Next", items = {
    { id = "no", title = "No", subtitle = "Terminal only" },
    { id = "yes", title = "Yes", subtitle = "Xfce and Chromium, opened in your browser", icon = "globe" },
  } })
  if not desktop then return end
  args[#args + 1] = desktop == "yes" and "--desktop" or "--desktop=false"

  -- Its size.
  local cpuItems = {}
  for _, n in ipairs(c.cpus.options) do
    cpuItems[#cpuItems + 1] = { id = tostring(n), title = n .. " CPUs", selected = n == c.cpus.default }
  end
  local cpus = answer(rex.ui.pick{ title = "CPUs for " .. name, confirm = "Next", items = cpuItems })
  if not cpus then return end
  args[#args + 1] = "--cpus=" .. cpus
  local memItems = {}
  for _, m in ipairs(c.memory.options) do
    memItems[#memItems + 1] = { id = m, title = m:gsub("G$", " GB"), selected = m == c.memory.default }
  end
  local memory = answer(rex.ui.pick{ title = "Memory for " .. name .. " (this Mac has " .. c.memory.host_gb .. " GB)", confirm = "Next", items = memItems })
  if not memory then return end
  args[#args + 1] = "--memory=" .. memory

  -- Internet access (Linux): open, or guarded by regent's proxy.
  if profile == "linux" then
    local egress = answer(rex.ui.pick{ title = "Internet access for " .. name, confirm = "Next", items = {
      { id = "open", title = "Open", subtitle = "Direct" },
      { id = "guarded", title = "Guarded", subtitle = "Only allowed hosts, through regent's proxy (regent egress)", icon = "lock" },
    } })
    if not egress then return end
    args[#args + 1] = "--egress=" .. egress
  end

  -- The idle stop, when there's no default.
  local idle = nil
  if c.idle.ask then
    local items = {}
    for _, o in ipairs(c.idle.options) do items[#items + 1] = { id = o.id, title = o.name } end
    idle = answer(rex.ui.pick{ title = "Stop " .. name .. " when idle? (connecting starts it again)", confirm = "Next", items = items })
    if not idle then return end
    args[#args + 1] = "--idle-stop=" .. idle
    asked = true
  end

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
      { id = "no", title = "No, just this once" },
      { id = "yes", title = "Yes", subtitle = "regent create won't ask again; change them with regent config" },
    } })
    if not keep then return end
    if keep == "yes" then
      regent("config", "set", "network", network)
      regent("config", "set", "agents", join(agents))
      if askedShare then regent("config", "set", "share", join(shared)) end
      if idle then regent("config", "set", "idle-stop", idle) end
    end
  elseif askedShare then
    regent("config", "set", "share", join(shared))
  end

  return progress(ctx, "regent create " .. name, args)
end }

-- open_tab opens a tab with a shell in environment name.
local function open_tab(ctx, name)
  local r = rex.call("session.new_window", {
    session_id = ctx.session_id,
    window_label = name,
    layout = { block = { flavor = SHELL, label = name, options = { command = { REGENT, "ssh", name }, interactive = true } } },
  })
  focus(ctx, r and r.block_ids and r.block_ids[1])
  return r
end

rex.action{ name = "regent_open", title = "Regent: Open Environment…", run = function(ctx)
  local name = pick("Open environment", "Open")
  if not name then return end
  for _, e in ipairs(environments()) do
    if e.name == name and e.state ~= "running" then regent("start", name) end
  end
  return open_tab(ctx, name)
end }

rex.action{ name = "regent_desktop", title = "Regent: Open Desktop…", run = function(ctx)
  local name = pick("Open desktop", "Open", function(e) return e.desktop end)
  if not name then return end
  for _, e in ipairs(environments()) do
    if e.name == name and e.state ~= "running" then regent("start", name) end
  end
  -- The tab keeps the forward open; closing it closes the desktop.
  return progress(ctx, name .. " desktop", { "desktop", name })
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
    local img = answer(rex.ui.pick{ title = "And its image?", confirm = "Remove", items = {
      { id = "delete", title = "Delete it", subtitle = "When no other environment or snapshot uses it (macOS images take tens of GB)" },
      { id = "keep", title = "Keep it", subtitle = "The next create with the same setup skips the build" },
    } })
    if not img then return end
    local args = { "rm", name, "--yes" }
    if img == "keep" then args[#args + 1] = "--keep-image" end
    return progress(ctx, "regent rm " .. name, args)
  end
end }

rex.action{ name = "regent_dashboard", title = "Regent: Dashboard", run = function(ctx)
  local r = rex.call("session.new_window", {
    session_id = ctx.session_id,
    window_label = "regent",
    layout = { block = { flavor = SHELL, label = "regent", options = { command = { "/usr/bin/env", "REGENT_NOTICE=1", REGENT, "dashboard" }, interactive = true } } },
  })
  focus(ctx, r and r.block_ids and r.block_ids[1])
  return r
end }

-- regent_notice is what regent shows in the Rex app when create, reset or rm that the
-- command center started ends (regent runs it with rex do): a prompt with the outcome, and for a new
-- environment an offer to open it.
rex.action{ name = "regent_notice", title = "Regent: Show the Last Result", run = function(ctx, a)
  a = a or {}
  local items = {}
  if a.open and a.open ~= "" and ctx.session_id then
    items[#items + 1] = { id = "open", title = "Open " .. a.open, subtitle = "A new tab with a shell in it", icon = "terminal" }
  end
  items[#items + 1] = { id = "ok", title = "OK", subtitle = a.detail }
  local r = answer(rex.ui.pick{ title = a.title or "regent", confirm = "OK", items = items })
  if r == "open" then return open_tab(ctx, a.open) end
end }
