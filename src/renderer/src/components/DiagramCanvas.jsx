import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import {
  Background, BackgroundVariant, BaseEdge, Controls, EdgeLabelRenderer, Handle, MarkerType, Position, ReactFlow,
  ReactFlowProvider, applyEdgeChanges, applyNodeChanges, getStraightPath, useNodesInitialized, useReactFlow,
} from '@xyflow/react'
import {
  Braces, Check, Copy, Database, Diamond, Download, GitFork, Layers, MoreHorizontal,
  Network, NotebookPen, Pencil, Plus, Redo2, Search, Square, Table2, Trash2, Undo2, X,
} from 'lucide-react'
import '@xyflow/react/dist/style.css'
import './diagramCanvas.css'
import {
  BOARD_KINDS, CODE_FORMATS, INSTRUCTIONS_LIMIT, LABEL_LIMIT, MAX_BOARDS, MAX_EDGES, MAX_NODES,
  MESSAGE_ROWS, NODE_KINDS, NOTES_LIMIT, buildDiagramPrompt, diagramConnection, diagramForAgent,
  diagramNode, entityFields, extractGeneratedCode, makeBoard, nodeLabel, nodeSize,
  restoreProject, sameConnection, serializeProject,
} from './diagramDocument.mjs'
import { TECHNOLOGIES, TECHNOLOGY_GROUPS } from './diagramStack.mjs'
import { DIAGRAM_TEMPLATES, TEMPLATE_BY_ID } from './diagramTemplates.mjs'
import { renderDiagramSVG } from './diagramSVG.mjs'
import { arrangeGraph } from './diagramArrange.mjs'

const KIND_ICONS = { step: Square, decision: Diamond, data: Database, note: NotebookPen, entity: Table2, participant: Network, lane: Layers }
const COMMANDS = ['step', 'decision', 'data', 'note']
const BOARD_TOOLS = { data: 'entity', sequence: 'participant', process: 'lane' }
const FIT_OPTIONS = { maxZoom: 1, padding: { top: '92px', right: '42px', bottom: '42px', left: '42px' } }
const DELETE_KEYS = ['Backspace', 'Delete']
const DEFAULT_EDGE = {
  type: 'smoothstep',
  markerEnd: { type: MarkerType.ArrowClosed, color: 'var(--diagram-edge)' },
  labelBgPadding: [6, 4],
  labelBgBorderRadius: 4,
}

function TechIcon({ technology, size = 18 }) {
  const glyph = TECHNOLOGIES[technology]
  if (!glyph) return <Network size={size} aria-hidden="true" />
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true">
      {glyph.outlined
        ? <path d={glyph.path} fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" />
        : <path d={glyph.path} fill="currentColor" />}
    </svg>
  )
}

function BlockNode({ data }) {
  const Icon = KIND_ICONS[data.kind] || Network
  const size = nodeSize(data)
  const title = nodeLabel(data)
  if (data.kind === 'lane') {
    return <div className="diagram-lane" style={size} title={title}>{title}</div>
  }
  if (data.kind === 'participant') {
    return (
      <div className="diagram-participant" style={size}>
        <div className="diagram-participant-head" title={title}><TechIcon technology={data.technology} /><span>{title}</span></div>
        <div className="diagram-lifeline" />
        {MESSAGE_ROWS.map((top, index) => (
          <React.Fragment key={top}>
            <Handle className="diagram-message-port diagram-receive-port" type="target" position={Position.Left}
              id={'receive-' + index} style={{ top, left: 'calc(50% - 5px)' }} />
            <Handle className="diagram-message-port diagram-send-port" type="source" position={Position.Right}
              id={'send-' + index} style={{ top, left: 'calc(50% + 5px)', right: 'auto' }} />
          </React.Fragment>
        ))}
      </div>
    )
  }
  return (
    <>
      <Handle id="in-left" type="target" position={Position.Left} />
      <Handle id="in-top" type="target" position={Position.Top} />
      {data.kind === 'entity' ? (
        <div className="diagram-entity" style={size}>
          <div className="diagram-entity-head" title={title}><Table2 size={16} /><span>{title}</span></div>
          <ul>{entityFields(data.notes).map((field, index) => <li key={index} title={field}>{field}</li>)}</ul>
        </div>
      ) : (
        <div className={'diagram-node-body diagram-node-' + data.kind} style={size} title={title}>
          {data.kind === 'technology' ? <TechIcon technology={data.technology} size={22} /> : <Icon size={17} aria-hidden="true" />}
          <span>{title}</span>
        </div>
      )}
      <Handle id="out-right" type="source" position={Position.Right} />
      <Handle id="out-bottom" type="source" position={Position.Bottom} />
    </>
  )
}
const NODE_TYPES = { block: BlockNode }

function MessageEdge({ id, sourceX, sourceY, targetX, targetY, label, style, markerEnd }) {
  const [path, x, y] = getStraightPath({ sourceX, sourceY, targetX, targetY })
  return (
    <>
      <BaseEdge id={id} path={path} style={style} markerEnd={markerEnd} />
      {label && (
        <EdgeLabelRenderer>
          <span className="diagram-message-label" style={{ left: x, top: y - 11 }}>{label}</span>
        </EdgeLabelRenderer>
      )}
    </>
  )
}
const EDGE_TYPES = { message: MessageEdge }

function initialProject(draftKey) {
  try {
    const raw = localStorage.getItem(draftKey)
    return { project: restoreProject(raw), error: '' }
  } catch {
    return { project: restoreProject(null), error: 'Could not load the saved project.' }
  }
}

function activeBoard(project) {
  return project.boards.find(({ id }) => id === project.active)
}

function DiagramLibraries({ library, onClose, onPickTemplate, onPickTechnology }) {
  const [query, setQuery] = useState('')
  const search = query.trim().toLowerCase()
  const filtered = Object.values(TECHNOLOGIES).filter(({ label, category, id }) =>
    (label + ' ' + category + ' ' + id).toLowerCase().includes(search),
  )

  return (
    <section className={'diagram-library diagram-library-' + library} aria-label={library === 'stack' ? 'Technology library' : 'Diagram templates'}>
      <div className="diagram-section-title">
        <h3>{library === 'stack' ? 'Technology library' : 'Start a diagram'}</h3>
        <button className="diagram-icon-button" type="button" aria-label="Close library" onClick={onClose}><X size={17} /></button>
      </div>
      {library === 'stack' ? (
        <>
          <label className="diagram-library-search">
            <Search size={15} aria-hidden="true" />
            <input aria-label="Search technologies" value={query} onChange={(event) => setQuery(event.target.value)}
              placeholder="Search Redis, Kafka, Docker…" />
          </label>
          <div className="diagram-library-options">
            {TECHNOLOGY_GROUPS.map((group) => {
              const items = filtered.filter(({ category }) => category === group)
              return items.length > 0 && (
                <section className="diagram-tech-group" key={group} aria-label={group}>
                  <h4>{group}</h4>
                  {items.map(({ id, label }) => (
                    <button key={id} className="diagram-tech-item" type="button" onClick={() => onPickTechnology(id)}>
                      <TechIcon technology={id} /> <span>{label}</span><Plus size={14} aria-hidden="true" />
                    </button>
                  ))}
                </section>
              )
            })}
            {filtered.length === 0 && <p className="diagram-model">No matching technologies.</p>}
          </div>
        </>
      ) : (
        <div className="diagram-template-options">
          {DIAGRAM_TEMPLATES.map((template) => (
            <button type="button" className="diagram-template-item" key={template.id} onClick={() => onPickTemplate(template)}>
              <span><strong>{template.name}</strong><small>{BOARD_KINDS[template.kind]}</small></span>
              <span>{template.description}</span>
            </button>
          ))}
        </div>
      )}
    </section>
  )
}

function DiagramEditor({ draftKey, modelLabel, aiConfig, onClose, onOpenCode }) {
  const dialog = useRef(null)
  const stage = useRef(null)
  const projectMenu = useRef(null)
  const importInput = useRef(null)
  const request = useRef(null)
  const needsFit = useRef(true)
  const [initial] = useState(() => initialProject(draftKey))
  const [project, setProject] = useState(initial.project)
  const persisted = useRef(serializeProject(initial.project))
  const history = useRef({ last: persisted.current, undo: [], redo: [] })
  const [historyState, setHistoryState] = useState({ undo: false, redo: false })
  const latestProject = useRef(project)
  latestProject.current = project
  const [storageError, setStorageError] = useState(initial.error)
  const [library, setLibrary] = useState(null)
  const [renaming, setRenaming] = useState(null)
  const [confirmDelete, setConfirmDelete] = useState(false)
  const [fileStatus, setFileStatus] = useState(null)
  const [fileBusy, setFileBusy] = useState(false)
  const [format, setFormat] = useState('typescript')
  const [instructions, setInstructions] = useState('')
  const [generation, setGeneration] = useState(null)
  const [busy, setBusy] = useState(false)
  const [agentError, setAgentError] = useState('')
  const [copied, setCopied] = useState(false)
  const { fitView, getNodes, getZoom, screenToFlowPosition, setCenter } = useReactFlow()
  const initialized = useNodesInitialized()
  const board = activeBoard(project)
  const { id: boardId, kind, graph } = board
  const { nodes, edges } = graph
  const node = nodes.find((item) => item.selected)
  const edge = !node && edges.find((item) => item.selected)
  const SelectionIcon = node ? KIND_ICONS[node.data.kind] || Network : GitFork
  const diagram = useMemo(() => diagramForAgent({ graph, kind }), [graph, kind])
  const signature = JSON.stringify(diagram)
  const isPrevious = generation && (generation.signature !== signature ||
    generation.format !== format || generation.instructions !== instructions.trim())
  const availableKinds = COMMANDS.concat(BOARD_TOOLS[kind] || [])

  useLayoutEffect(() => {
    const element = dialog.current
    element.showModal()
    return () => { if (element.open) element.close() }
  }, [])

  useEffect(() => {
    if (!initialized || !needsFit.current || !nodes.length) return
    const frame = requestAnimationFrame(() => {
      const rendered = getNodes()
      if (rendered.length !== nodes.length || !rendered.every((item) =>
        item.measured?.width && nodes.some(({ id }) => id === item.id))) return
      needsFit.current = false
      void fitView(FIT_OPTIONS)
    })
    return () => cancelAnimationFrame(frame)
  }, [boardId, nodes, initialized, fitView, getNodes])

  useEffect(() => {
    const layout = window.matchMedia('(max-width: 850px)')
    let frame
    const refit = () => { frame = requestAnimationFrame(() => { void fitView(FIT_OPTIONS) }) }
    layout.addEventListener('change', refit)
    return () => {
      layout.removeEventListener('change', refit)
      cancelAnimationFrame(frame)
    }
  }, [fitView])

  useEffect(() => () => request.current?.abort(), [])

  useEffect(() => {
    if (nodes.some((item) => item.dragging)) return
    const serialized = serializeProject(project)
    const editHistory = history.current
    if (serialized !== editHistory.last) {
      const previous = editHistory.last
      editHistory.last = serialized
      const boardsOnly = (snapshot) => snapshot.slice(snapshot.indexOf(',"boards":'))
      if (boardsOnly(serialized) !== boardsOnly(previous)) {
        editHistory.undo = [...editHistory.undo.slice(-24), previous]
        editHistory.redo = []
        setHistoryState({ undo: true, redo: false })
      }
    }
    if (serialized === persisted.current) return
    try {
      localStorage.setItem(draftKey, serialized)
      persisted.current = serialized
      setStorageError('')
    } catch {
      setStorageError('Could not save this project on this device.')
    }
  }, [draftKey, project, nodes])

  const setGraph = (updater) => {
    setProject((current) => ({
      ...current,
      boards: current.boards.map((item) => item.id === boardId ? { ...item, graph: updater(item.graph) } : item),
    }))
  }

  const stopGeneration = () => {
    request.current?.abort()
    request.current = null
    setBusy(false)
  }

  const prepareBoard = () => {
    stopGeneration()
    needsFit.current = true
    setGeneration(null)
    setCopied(false)
    setAgentError('')
    setLibrary(null)
    setRenaming(null)
    setConfirmDelete(false)
    if (projectMenu.current) projectMenu.current.open = false
  }

  const navigateHistory = (direction) => {
    const editHistory = history.current
    const snapshot = editHistory[direction].pop()
    if (!snapshot) return
    const opposite = direction === 'undo' ? 'redo' : 'undo'
    editHistory[opposite].push(editHistory.last)
    editHistory.last = snapshot
    const restored = restoreProject(snapshot)
    if (restored.active !== boardId) prepareBoard()
    setProject(restored)
    setHistoryState({ undo: editHistory.undo.length > 0, redo: editHistory.redo.length > 0 })
  }

  const onCanvasKeys = (event) => {
    if ((!event.ctrlKey && !event.metaKey) || event.altKey ||
        event.target.closest('input,textarea,select,[contenteditable]')) return
    const key = event.key.toLowerCase()
    if (key !== 'z' && key !== 'y') return
    event.preventDefault()
    navigateHistory(key === 'y' || event.shiftKey ? 'redo' : 'undo')
  }

  const changeBoard = (id) => {
    if (id === boardId) return
    prepareBoard()
    setProject((current) => ({ ...current, active: id }))
  }

  const addBoard = (template) => {
    if (project.boards.length >= MAX_BOARDS) return
    const newBoard = makeBoard(template.name, template.kind, template.create())
    prepareBoard()
    setProject((current) => current.boards.length < MAX_BOARDS
      ? { boards: [...current.boards, newBoard], active: newBoard.id } : current)
  }

  const duplicateBoard = () => {
    if (project.boards.length >= MAX_BOARDS) return
    const name = board.name.slice(0, LABEL_LIMIT - 5) + ' copy'
    const copy = makeBoard(name, kind, graph)
    prepareBoard()
    setProject((current) => current.boards.length < MAX_BOARDS
      ? { boards: [...current.boards, copy], active: copy.id } : current)
  }

  const renameBoard = (event) => {
    event.preventDefault()
    const name = renaming.trim()
    if (!name) return
    setProject((current) => ({
      ...current, boards: current.boards.map((item) => item.id === boardId ? { ...item, name } : item),
    }))
    setRenaming(null)
  }

  const deleteBoard = () => {
    if (project.boards.length <= 1) return
    const index = project.boards.findIndex(({ id }) => id === boardId)
    const remaining = project.boards.filter(({ id }) => id !== boardId)
    prepareBoard()
    setProject({ boards: remaining, active: remaining[Math.min(index, remaining.length - 1)].id })
  }

  const updateNodes = (changes) => {
    setGraph((current) => {
      const nextNodes = applyNodeChanges(changes, current.nodes)
      const removed = new Set(changes.filter((change) => change.type === 'remove').map((change) => change.id))
      return {
        nodes: nextNodes, edges: removed.size
          ? current.edges.filter(({ source, target }) => !removed.has(source) && !removed.has(target))
          : current.edges,
      }
    })
  }

  const updateEdges = (changes) => {
    setGraph((current) => ({ ...current, edges: applyEdgeChanges(changes, current.edges) }))
  }

  const validConnection = (connection) => edges.length < MAX_EDGES &&
    !!diagramConnection(nodes, connection) && !edges.some((item) => sameConnection(item, connection))

  const connect = (connection) => {
    const id = crypto.randomUUID()
    setGraph((current) => {
      const next = diagramConnection(current.nodes, { ...connection, id })
      if (!next || current.edges.length >= MAX_EDGES || current.edges.some((item) => sameConnection(item, next))) return current
      return { ...current, edges: [...current.edges, next] }
    })
  }

  const addNode = (type, technology) => {
    if (nodes.length >= MAX_NODES) return
    needsFit.current = false
    const bounds = stage.current.getBoundingClientRect()
    const center = screenToFlowPosition({ x: bounds.left + bounds.width / 2, y: bounds.top + bounds.height / 2 })
    const visibleStart = screenToFlowPosition({ x: bounds.left + 16, y: bounds.top + 76 })
    const visibleEnd = screenToFlowPosition({ x: bounds.right - 16, y: bounds.bottom - 22 })
    const { width, height } = nodeSize({ kind: type, notes: '' })
    const offsets = type === 'participant' ? [[0, 0], [245, 0], [-245, 0]] :
      [[0, 0], [245, 0], [-245, 0], [0, 135], [245, 135], [-245, 135], [0, -135]]
    const sequenceAnchor = type === 'participant' && nodes.find(({ data }) => data.kind === 'participant')
    const yOrigin = sequenceAnchor ? sequenceAnchor.position.y : center.y - height / 2
    const position = offsets.map(([x, y]) => ({ x: center.x - width / 2 + x, y: yOrigin + y }))
      .find(({ x, y }) => x >= visibleStart.x && y >= visibleStart.y && x + width <= visibleEnd.x &&
        y + height <= visibleEnd.y && !nodes.some((item) => {
          if (item.data.kind === 'lane') return false
          const size = nodeSize(item.data)
          return x < item.position.x + size.width + 22 && x + width + 22 > item.position.x &&
            y < item.position.y + size.height + 22 && y + height + 22 > item.position.y
        }))
    const point = position ?? {
      x: nodes.length ? Math.max(...nodes.map((item) => item.position.x + nodeSize(item.data).width)) + 53 : center.x - width / 2,
      y: yOrigin,
    }
    const title = TECHNOLOGIES[technology]?.label || NODE_KINDS[type].initial
    const created = diagramNode(crypto.randomUUID(), type, title, point.x, point.y, { technology })
    setGraph((current) => ({
      nodes: [...current.nodes.map((item) => ({ ...item, selected: false })), { ...created, selected: true }],
      edges: current.edges.map((item) => ({ ...item, selected: false })),
    }))
    if (!position) {
      if (type === 'lane') requestAnimationFrame(() => { void fitView(FIT_OPTIONS) })
      else void setCenter(point.x + width / 2, point.y + height / 2, { zoom: getZoom() })
    }
  }

  const editNode = (field, value) => {
    setGraph((current) => ({
      ...current,
      nodes: current.nodes.map((item) => item.id === node.id ? { ...item, data: { ...item.data, [field]: value } } : item),
    }))
  }

  const editEdge = (fields) => {
    setGraph((current) => ({
      ...current, edges: current.edges.map((item) => item.id === edge.id ? { ...item, ...fields } : item),
    }))
  }

  const autoArrange = () => {
    if (projectMenu.current) projectMenu.current.open = false
    setGraph((current) => arrangeGraph({ kind, graph: current }))
    requestAnimationFrame(() => { void fitView(FIT_OPTIONS) })
  }

  const loadFlowExample = () => {
    needsFit.current = true
    setGraph(() => TEMPLATE_BY_ID['order-flow'].create())
  }

  const generate = async (event) => {
    event.preventDefault()
    if (request.current || !nodes.some(({ data }) => data.kind !== 'lane')) return
    const controller = new AbortController()
    request.current = controller
    setBusy(true)
    setAgentError('')
    setCopied(false)
    try {
      const prompt = buildDiagramPrompt(diagram, format, instructions)
      const response = await window.api.generateDiagramCode(prompt, aiConfig, controller.signal)
      if (controller.signal.aborted) return
      const code = extractGeneratedCode(response)
      setGeneration({ code, signature, format, instructions: instructions.trim() })
    } catch (error) {
      if (!controller.signal.aborted) setAgentError(error.message || 'Code generation failed.')
    } finally {
      if (request.current === controller) {
        request.current = null
        setBusy(false)
      }
    }
  }

  const copyCode = async () => {
    setAgentError('')
    try {
      await navigator.clipboard.writeText(generation.code)
      setCopied(true)
    } catch {
      setAgentError('Could not copy. Select the code in the preview or open it in the editor.')
    }
  }

  const saveExport = async (svg) => {
    if (fileBusy) return
    setFileBusy(true)
    setFileStatus(null)
    if (projectMenu.current) projectMenu.current.open = false
    try {
      const name = board.name.replace(/[^\p{L}\p{N}_.-]+/gu, '-').replace(/^[.-]+|[.-]+$/g, '') || 'diagram'
      const value = svg ? renderDiagramSVG(board) : serializeProject(project, 2)
      const path = await window.api.exportDiagram(svg ? 'svg' : 'project', name, value)
      if (!path) return
      setFileStatus({ message: svg ? 'SVG saved' : 'Project saved' })
    } catch (error) {
      setFileStatus({ message: error.message || 'Export failed.', error: true })
    } finally {
      setFileBusy(false)
    }
  }

  const importProject = async (event) => {
    const file = event.target.files?.[0]
    event.target.value = ''
    if (!file) return
    setFileStatus(null)
    try {
      if (file.size > 2 * 1024 * 1024) throw new Error('The diagram project must be under 2 MiB.')
      const raw = await file.text()
      if (!raw.trim()) throw new Error('The project file is empty.')
      const imported = restoreProject(raw)
      const count = latestProject.current.boards.length
      if (count + imported.boards.length > MAX_BOARDS) {
        throw new Error('This project has room for ' + (MAX_BOARDS - count) + ' more diagrams.')
      }
      const additions = imported.boards.map((item) => makeBoard(item.name, item.kind, item.graph))
      prepareBoard()
      setProject((current) => ({ boards: [...current.boards, ...additions], active: additions[0].id }))
      setFileStatus({ message: 'Diagrams imported' })
    } catch (error) {
      setFileStatus({ message: error.message || 'Could not import this project.', error: true })
    }
  }

  return (
    <dialog ref={dialog} className="diagram-dialog" aria-labelledby="diagram-title" onKeyDown={onCanvasKeys}
      onCancel={(event) => {
        event.preventDefault()
        if (library) setLibrary(null)
        else if (renaming !== null || confirmDelete) { setRenaming(null); setConfirmDelete(false) }
        else onClose()
      }}>
      <header className="diagram-header">
        <GitFork size={19} aria-hidden="true" />
        <h2 id="diagram-title">Diagram Canvas</h2>
        <span className={'diagram-draft-status' + (fileStatus?.error || storageError ? ' diagram-status-error' : '')} role="status">
          {fileStatus && !fileStatus.error && <Check size={13} aria-hidden="true" />}
          <span>{fileStatus?.message || storageError || 'Local project'}</span>
        </span>
        <button className="diagram-button" type="button" onClick={() => saveExport(true)} disabled={fileBusy || !nodes.length}>
          <Download size={15} aria-hidden="true" /> Export SVG
        </button>
        <button className="diagram-icon-button" aria-label="Close canvas" type="button" onClick={onClose}><X size={20} /></button>
      </header>

      <div className="diagram-project-bar">
        <div className="diagram-board-tabs" role="group" aria-label="Project diagrams">
          {project.boards.map((item) => (
            <button className="diagram-board-tab" type="button" key={item.id} aria-pressed={item.id === boardId}
              title={BOARD_KINDS[item.kind]} onClick={() => changeBoard(item.id)}>{item.name}</button>
          ))}
        </div>
        <div className="diagram-project-actions">
          <button className="diagram-icon-button" type="button" title="Undo" aria-label="Undo diagram edit" disabled={!historyState.undo} onClick={() => navigateHistory('undo')}><Undo2 size={16} /></button>
          <button className="diagram-icon-button" type="button" title="Redo" aria-label="Redo diagram edit" disabled={!historyState.redo} onClick={() => navigateHistory('redo')}><Redo2 size={16} /></button>
          <button className="diagram-button" type="button" disabled={project.boards.length >= MAX_BOARDS}
            aria-expanded={library === 'templates'} onClick={() => setLibrary(library === 'templates' ? null : 'templates')}>
            <Plus size={15} aria-hidden="true" /> New diagram
          </button>
          <details className="diagram-project-menu" ref={projectMenu}>
            <summary className="diagram-icon-button" aria-label="Project actions"><MoreHorizontal size={19} /></summary>
            <div className="diagram-project-menu-list">
              <button type="button" onClick={() => { projectMenu.current.open = false; setRenaming(board.name) }}><Pencil size={15} /> Rename diagram</button>
              <button type="button" disabled={project.boards.length >= MAX_BOARDS} onClick={duplicateBoard}><Copy size={15} /> Duplicate diagram</button>
              <button type="button" disabled={kind === 'process' || nodes.length < 2} onClick={autoArrange}><Network size={15} /> Auto-arrange</button>
              <button type="button" disabled={fileBusy} onClick={() => saveExport(false)}><Download size={15} /> Export project</button>
              <button type="button" disabled={project.boards.length >= MAX_BOARDS}
                onClick={() => { projectMenu.current.open = false; importInput.current.click() }}><Plus size={15} /> Import diagrams</button>
              <button type="button" disabled={project.boards.length <= 1}
                onClick={() => { projectMenu.current.open = false; setConfirmDelete(true) }}><Trash2 size={15} /> Delete diagram</button>
            </div>
          </details>
          <input type="file" ref={importInput} accept=".json,application/json" hidden onChange={importProject} />
        </div>
      </div>

      <div className="diagram-workspace">
        <div className="diagram-stage" ref={stage} role="region" aria-label="Diagram editor">
          <ReactFlow
            nodes={nodes} edges={edges} nodeTypes={NODE_TYPES} edgeTypes={EDGE_TYPES} defaultEdgeOptions={DEFAULT_EDGE}
            onNodesChange={updateNodes} onEdgesChange={updateEdges} onConnect={connect} isValidConnection={validConnection}
            deleteKeyCode={DELETE_KEYS} minZoom={0.2} maxZoom={2.5} proOptions={{ hideAttribution: true }}
          >
            <Background variant={BackgroundVariant.Dots} gap={24} size={1.1} color="var(--diagram-grid)" />
            <Controls aria-label="Canvas view" showInteractive={false} />
          </ReactFlow>
          <div className="diagram-tools" role="group" aria-label="Add a block">
            {availableKinds.map((item) => {
              const Icon = KIND_ICONS[item]
              return (
                <button key={item} type="button" className="diagram-button" disabled={nodes.length >= MAX_NODES}
                  onClick={() => addNode(item)} aria-label={'Add ' + NODE_KINDS[item].label.toLowerCase()}>
                  <Icon size={15} aria-hidden="true" /> {NODE_KINDS[item].label}
                </button>
              )
            })}
            <button className="diagram-button diagram-stack-toggle" type="button" disabled={nodes.length >= MAX_NODES}
              aria-expanded={library === 'stack'} onClick={() => setLibrary(library === 'stack' ? null : 'stack')}>
              <Layers size={15} aria-hidden="true" /> Components
            </button>
          </div>
          {library && (
            <DiagramLibraries key={library} library={library} onClose={() => setLibrary(null)} onPickTemplate={addBoard}
              onPickTechnology={(component) => { addNode(kind === 'sequence' ? 'participant' : 'technology', component); setLibrary(null) }} />
          )}
          {nodes.length === 0 && !library && (
            <div className="diagram-empty">
              <GitFork size={29} aria-hidden="true" />
              <h3>{kind === 'flow' ? 'Sketch a flow' : 'Sketch the design'}</h3>
              <p>Add blocks or stack components, then drag between their connection points.</p>
              <button className="diagram-button" type="button" onClick={kind === 'flow' ? loadFlowExample : () => setLibrary('templates')}>
                {kind === 'flow' ? 'Load example' : 'Browse templates'}
              </button>
            </div>
          )}
          {edges.length >= MAX_EDGES && <p className="diagram-edge-limit" role="status">Connection limit reached</p>}
          {renaming !== null && (
            <form className="diagram-board-confirm" onSubmit={renameBoard}>
              <label className="diagram-field">Diagram name
                <input autoFocus maxLength={LABEL_LIMIT} value={renaming} onChange={(event) => setRenaming(event.target.value)} />
              </label>
              <div className="diagram-actions">
                <button className="diagram-button diagram-primary" type="submit" disabled={!renaming.trim()}>Rename</button>
                <button className="diagram-button" type="button" onClick={() => setRenaming(null)}>Cancel</button>
              </div>
            </form>
          )}
          {confirmDelete && (
            <section className="diagram-board-confirm" aria-label="Confirm delete">
              <p>Delete “{board.name}” from this project?</p>
              <div className="diagram-actions">
                <button className="diagram-button" type="button" onClick={deleteBoard}>Delete diagram</button>
                <button className="diagram-button" type="button" onClick={() => setConfirmDelete(false)}>Cancel</button>
              </div>
            </section>
          )}
        </div>

        <aside className="diagram-inspector" aria-label="Diagram details and AI agent">
          {(node || edge) && (
            <section className="diagram-section diagram-selection">
              <div className="diagram-section-title">
                <h3><SelectionIcon size={16} aria-hidden="true" />{node ? NODE_KINDS[node.data.kind].label : 'Connection'}</h3>
                <button type="button" className="diagram-icon-button" aria-label="Delete selection"
                  onClick={() => node
                    ? updateNodes([{ type: 'remove', id: node.id }])
                    : updateEdges([{ type: 'remove', id: edge.id }])}><Trash2 size={15} /></button>
              </div>
              <label className="diagram-field">Label
                <input value={node ? node.data.label : edge.label || ''} maxLength={LABEL_LIMIT}
                  onChange={(event) => node ? editNode('label', event.target.value) : editEdge({ label: event.target.value })} />
              </label>
              {node && (
                <label className="diagram-field">{node.data.kind === 'entity' ? 'Columns' : 'Notes'}
                  <textarea rows={node.data.kind === 'entity' ? 4 : 2} maxLength={NOTES_LIMIT} value={node.data.notes}
                    onChange={(event) => editNode('notes', event.target.value)}
                    placeholder={node.data.kind === 'entity' ? 'One column per line' : 'Behavior or details for the agent'} />
                </label>
              )}
              {edge && (
                <label className="diagram-checkbox">
                  <input type="checkbox" checked={edge.data?.dashed === true} onChange={(event) => editEdge(event.target.checked
                    ? { data: { dashed: true }, style: { strokeDasharray: '6 5' } }
                    : { data: undefined, style: undefined })} />
                  Dashed connection
                </label>
              )}
            </section>
          )}

          <section className="diagram-section diagram-agent" aria-labelledby="diagram-agent-heading">
            <div className="diagram-section-title">
              <h3 id="diagram-agent-heading"><Braces size={18} aria-hidden="true" /> Diagram to code</h3>
            </div>
            <p className="diagram-model">AI Agent · {modelLabel}</p>
            <form className="diagram-agent-form" onSubmit={generate}>
              <label className="diagram-field">
                Output
                <select value={format} onChange={(event) => setFormat(event.target.value)}>
                  {Object.entries(CODE_FORMATS).map(([id, spec]) => <option key={id} value={id}>{spec.label}</option>)}
                </select>
              </label>
              <label className="diagram-field">
                Instructions <span className="diagram-optional">optional</span>
                <textarea rows={2} value={instructions} maxLength={INSTRUCTIONS_LIMIT}
                  onChange={(event) => setInstructions(event.target.value)} placeholder="For example, use the standard library" />
              </label>
              <div className="diagram-actions">
                <button className="diagram-button diagram-primary" type="submit"
                  disabled={busy || !nodes.some(({ data }) => data.kind !== 'lane')}>
                  <Braces size={16} aria-hidden="true" /> {busy ? 'Generating…' : 'Generate code'}
                </button>
                {busy && <button className="diagram-button" type="button" onClick={stopGeneration}>Stop</button>}
              </div>
            </form>
            {agentError && <p className="diagram-error" role="alert">{agentError}</p>}
            {generation && (
              <div className="diagram-result">
                <div className="diagram-section-title"><h3>Generated code</h3><span>{CODE_FORMATS[generation.format].label}</span></div>
                {isPrevious && <p className="diagram-model" role="status">The diagram or instructions have changed since this draft.</p>}
                <pre tabIndex={0} aria-label="Generated code"><code>{generation.code}</code></pre>
                <div className="diagram-actions">
                  <button className="diagram-button" type="button" onClick={copyCode}>
                    {copied ? <Check size={15} /> : <Copy size={15} />} {copied ? 'Copied' : 'Copy'}
                  </button>
                  <button className="diagram-button" type="button"
                    onClick={() => onOpenCode(CODE_FORMATS[generation.format].filename, generation.code)}>Open in editor</button>
                </div>
              </div>
            )}
          </section>
        </aside>
      </div>
    </dialog>
  )
}

export function DiagramCanvas(props) {
  return <ReactFlowProvider><DiagramEditor {...props} /></ReactFlowProvider>
}
