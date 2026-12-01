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

-- focus moves the keyboard to block, and again after the action has returned: the
-- palette that ran it gives focus back to where it was when it closes, which happens
-- after the action ends.
local function focus(ctx, block)
  if not block then return end
  local function go() pcall(rex.call, "session.focus_block", { session_id = ctx.session_id, block_id = block }) end
  go()
  rex.after(0.15, go)
  rex.after(0.4, go)
end

-- open_float runs regent with args in a floating terminal over the current window,
-- and keeps it open until enter so the result can be read.
local function open_float(ctx, label, args)
  local argv = { "/bin/sh", "-c", '"$@"; s=$?; echo; printf "Press enter to close"; read _; exit $s', "regent", REGENT }
  for _, a in ipairs(args) do argv[#argv + 1] = a end
  -- Through the login shell (not shell = "none"), so the PATH is the one your
  -- terminals have and regent finds your agents and tools.
  local r = rex.call("session.new_layer", {
    session_id = ctx.session_id,
    window_id = window_of(ctx),
    bounds = { 0.08, 0.06, 0.84, 0.88 },
    focus = true,
    layout = { block = { flavor = SHELL, label = label, options = { command = argv, interactive = true } } },
  })
  focus(ctx, r and r.block_ids and r.block_ids[1])
  return r
end

-- float opens the floating terminal from a queued action, which the app runs after the
-- current one has ended and the palette has closed, so the new pane keeps the focus
-- (the palette gives focus back to where it was when it closes).
local function float(ctx, label, args)
  local ok = pcall(rex.client.queue, "regent_float", { label = label, args = rex.json.encode(args) })
  if not ok then return open_float(ctx, label, args) end
end

rex.action{ name = "regent_float", title = "Regent: Open in Floating Pane (used by the others)", run = function(ctx, a)
  return open_float(ctx, a.label or "regent", rex.json.decode(a.args or "[]") or {})
end }

local function running(e) return e.state == "running" end
local function stopped(e) return e.state ~= "running" end

rex.action{ name = "regent_new", title = "Regent: New Environment", run = function(ctx)
  local name = answer(rex.ui.input{ title = "New environment", placeholder = "dev", confirm = "Create" })
  if not name or name == "" then return end
  return float(ctx, "regent create " .. name, { "create", name })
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
    return float(ctx, "regent reset " .. name, { "reset", name })
  end
end }

rex.action{ name = "regent_rm", title = "Regent: Remove Environment…", run = function(ctx)
  local name = pick("Remove environment", "Remove")
  if not name then return end
  if confirm("Remove " .. name .. "?", "Remove " .. name, "Deletes its system and home; shared logins stay on this Mac") then
    return float(ctx, "regent rm " .. name, { "rm", name, "--yes" })
  end
end }

rex.action{ name = "regent_dashboard", title = "Regent: Dashboard", run = function(ctx)
  return float(ctx, "regent", {})
end }
