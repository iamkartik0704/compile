import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import {
  Background, BackgroundVariant, Controls, Handle, MarkerType, Position, ReactFlow,
  ReactFlowProvider, addEdge, applyEdgeChanges, applyNodeChanges, useNodesInitialized, useReactFlow,
} from '@xyflow/react'
import { Braces, Check, Copy, Database, Diamond, GitFork, NotebookPen, Square, Trash2, X } from 'lucide-react'
import '@xyflow/react/dist/style.css'
import './diagramCanvas.css'
import {
  CODE_FORMATS, INSTRUCTIONS_LIMIT, LABEL_LIMIT, MAX_EDGES, MAX_NODES, NODE_KINDS, NOTES_LIMIT,
  buildDiagramPrompt, diagramForAgent, extractGeneratedCode, restoreDiagram, serializeDiagram,
} from './diagramDocument.mjs'

const KIND_ICONS = { step: Square, decision: Diamond, data: Database, note: NotebookPen }
const DEFAULT_EDGE = {
  type: 'smoothstep',
  markerEnd: { type: MarkerType.ArrowClosed, color: 'var(--diagram-edge)' },
  labelBgPadding: [6, 4],
  labelBgBorderRadius: 4,
}
const DELETE_KEYS = ['Backspace', 'Delete']
const FIT_OPTIONS = { maxZoom: 1, padding: 0.25 }

function BlockNode({ data }) {
  const Icon = KIND_ICONS[data.kind]
  return (
    <>
      <Handle id="in-left" type="target" position={Position.Left} />
      <Handle id="in-top" type="target" position={Position.Top} />
      <div className={'diagram-node-body diagram-node-' + data.kind}>
        <Icon size={17} aria-hidden="true" />
        <span>{data.label.trim() || NODE_KINDS[data.kind].initial}</span>
      </div>
      <Handle id="out-right" type="source" position={Position.Right} />
      <Handle id="out-bottom" type="source" position={Position.Bottom} />
    </>
  )
}
const NODE_TYPES = { block: BlockNode }

function exampleDiagram() {
  const node = (id, kind, label, x, y) => ({
    id, type: 'block', position: { x, y }, data: { kind, label, notes: '' },
  })
  const edge = (source, target, sourceHandle, targetHandle, label = '') => ({
    id: source + '-' + target, source, target, sourceHandle, targetHandle, label,
  })
  return {
    nodes: [
      node('request', 'step', 'Create order', 0, 28),
      node('stock', 'decision', 'In stock?', 230, 28),
      node('saved', 'data', 'Save order', 460, 28),
      node('reject', 'step', 'Return sold out', 230, 173),
    ],
    edges: [
      edge('request', 'stock', 'out-right', 'in-left'),
      edge('stock', 'saved', 'out-right', 'in-left', 'Yes'),
      edge('stock', 'reject', 'out-bottom', 'in-top', 'No'),
    ],
  }
}

function DiagramEditor({ draftKey, modelLabel, aiConfig, onClose, onOpenCode }) {
  const dialog = useRef(null)
  const stage = useRef(null)
  const request = useRef(null)
  const needsFit = useRef(true)
  const [initial] = useState(() => {
    try {
      return { graph: restoreDiagram(localStorage.getItem(draftKey)), error: '' }
    } catch {
      return { graph: restoreDiagram(null), error: 'Could not load the saved draft.' }
    }
  })
  const [graph, setGraph] = useState(initial.graph)
  const persisted = useRef(serializeDiagram(initial.graph))
  const [storageError, setStorageError] = useState(initial.error)
  const [format, setFormat] = useState('typescript')
  const [instructions, setInstructions] = useState('')
  const [generation, setGeneration] = useState(null)
  const [busy, setBusy] = useState(false)
  const [agentError, setAgentError] = useState('')
  const [copied, setCopied] = useState(false)
  const { fitView, getZoom, screenToFlowPosition, setCenter } = useReactFlow()
  const nodesInitialized = useNodesInitialized()
  const { nodes, edges } = graph
  const node = nodes.find((item) => item.selected)
  const edge = !node && edges.find((item) => item.selected)
  const diagram = useMemo(() => diagramForAgent(graph), [graph])
  const signature = JSON.stringify(diagram)
  const isPrevious = generation && (
    generation.signature !== signature || generation.format !== format ||
    generation.instructions !== instructions.trim()
  )

  useLayoutEffect(() => {
    const element = dialog.current
    element.showModal()
    return () => { if (element.open) element.close() }
  }, [])

  useEffect(() => {
    if (!nodesInitialized || !needsFit.current) return
    needsFit.current = false
    void fitView(FIT_OPTIONS)
  }, [nodesInitialized, fitView])

  useEffect(() => {
    const layout = window.matchMedia('(max-width: 740px)')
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
    const serialized = serializeDiagram(graph)
    if (serialized === persisted.current) return
    try {
      localStorage.setItem(draftKey, serialized)
      persisted.current = serialized
      setStorageError('')
    } catch {
      setStorageError('Could not save this draft on this device.')
    }
  }, [draftKey, graph, nodes])

  const updateNodes = (changes) => {
    setGraph((current) => {
      const nextNodes = applyNodeChanges(changes, current.nodes)
      const removed = new Set(changes.filter((change) => change.type === 'remove').map((change) => change.id))
      return {
        nodes: nextNodes,
        edges: removed.size
          ? current.edges.filter(({ source, target }) => !removed.has(source) && !removed.has(target))
          : current.edges,
      }
    })
  }

  const updateEdges = (changes) => {
    setGraph((current) => ({ ...current, edges: applyEdgeChanges(changes, current.edges) }))
  }

  const validConnection = ({ source, target }) => source !== target &&
    edges.length < MAX_EDGES && !edges.some((link) => link.source === source && link.target === target)

  const connect = (connection) => {
    setGraph((current) => {
      if (current.edges.length >= MAX_EDGES || connection.source === connection.target ||
          current.edges.some(({ source, target }) => source === connection.source && target === connection.target)) {
        return current
      }
      return { ...current, edges: addEdge({ ...connection, label: '' }, current.edges) }
    })
  }

  const addNode = (kind) => {
    needsFit.current = false
    const bounds = stage.current.getBoundingClientRect()
    const center = screenToFlowPosition({ x: bounds.left + bounds.width / 2, y: bounds.top + bounds.height / 2 })
    const topLeft = screenToFlowPosition({ x: bounds.left + 18, y: bounds.top + 76 })
    const bottomRight = screenToFlowPosition({ x: bounds.right - 18, y: bounds.bottom - 24 })
    const offsets = [[0, 0], [230, 0], [-230, 0], [0, 112], [230, 112], [-230, 112], [0, -112]]
    const position = offsets.map(([x, y]) => ({ x: center.x - 78 + x, y: center.y - 33 + y }))
      .find(({ x, y }) => x >= topLeft.x && y >= topLeft.y && x + 156 <= bottomRight.x &&
        y + 65 <= bottomRight.y && !nodes.some((item) => (
          x < item.position.x + 174 && x + 174 > item.position.x &&
          y < item.position.y + (item.measured?.height ?? 65) + 18 && y + 83 > item.position.y
        )))
    const nextPosition = position ?? {
      x: nodes.length ? Math.max(...nodes.map((item) => item.position.x)) + 230 : center.x - 78,
      y: center.y - 33,
    }
    const id = crypto.randomUUID()
    setGraph((current) => current.nodes.length >= MAX_NODES ? current : ({
      nodes: [
        ...current.nodes.map((item) => item.selected ? { ...item, selected: false } : item),
        { id, type: 'block', position: nextPosition, selected: true, data: { kind, label: NODE_KINDS[kind].initial, notes: '' } },
      ],
      edges: current.edges.map((item) => item.selected ? { ...item, selected: false } : item),
    }))
    if (!position) void setCenter(nextPosition.x + 78, nextPosition.y + 32, { zoom: getZoom() })
  }

  const updateSelectedNode = (field, value) => {
    setGraph((current) => ({
      ...current,
      nodes: current.nodes.map((item) => item.id === node.id
        ? { ...item, data: { ...item.data, [field]: value } }
        : item),
    }))
  }

  const generate = async (event) => {
    event.preventDefault()
    if (request.current || diagram.nodes.length === 0) return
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

  const stopGeneration = () => {
    request.current?.abort()
    request.current = null
    setBusy(false)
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

  return (
    <dialog ref={dialog} className="diagram-dialog" aria-labelledby="diagram-title"
      onCancel={(event) => { event.preventDefault(); onClose() }}>
      <header className="diagram-header">
        <GitFork size={19} aria-hidden="true" />
        <h2 id="diagram-title">Diagram Canvas</h2>
        <span className="diagram-draft-status" role="status">{storageError || 'Local draft'}</span>
        <button className="diagram-icon-button" aria-label="Close canvas" type="button" onClick={onClose}><X size={20} /></button>
      </header>

      <div className="diagram-workspace">
        <div className="diagram-stage" ref={stage} role="region" aria-label="Diagram editor">
          <ReactFlow
            nodes={nodes} edges={edges} nodeTypes={NODE_TYPES} defaultEdgeOptions={DEFAULT_EDGE}
            onNodesChange={updateNodes} onEdgesChange={updateEdges} onConnect={connect}
            isValidConnection={validConnection} deleteKeyCode={DELETE_KEYS}
            minZoom={0.25} maxZoom={2.5} proOptions={{ hideAttribution: true }}
          >
            <Background variant={BackgroundVariant.Dots} gap={22} size={1.4} color="var(--diagram-grid)" />
            <Controls aria-label="Canvas view" showInteractive={false} />
          </ReactFlow>
          <div className="diagram-tools" role="group" aria-label="Add a block">
            {Object.entries(KIND_ICONS).map(([kind, Icon]) => (
              <button key={kind} type="button" className="diagram-button" disabled={nodes.length >= MAX_NODES}
                onClick={() => addNode(kind)} aria-label={'Add ' + NODE_KINDS[kind].label.toLowerCase()}>
                <Icon size={15} aria-hidden="true" /> {NODE_KINDS[kind].label}
              </button>
            ))}
          </div>
          {nodes.length === 0 && (
            <div className="diagram-empty">
              <GitFork size={29} aria-hidden="true" />
              <h3>Sketch a flow</h3>
              <p>Add a block, then drag between its connection points.</p>
              <button className="diagram-button" type="button" onClick={() => {
                needsFit.current = true
                setGraph(exampleDiagram())
              }}>Load example</button>
            </div>
          )}
          {edges.length >= MAX_EDGES && <p className="diagram-edge-limit" role="status">Connection limit reached</p>}
        </div>

        <aside className="diagram-inspector" aria-label="Diagram details and AI agent">
          {(node || edge) && (
            <section className="diagram-section">
              <div className="diagram-section-title">
                <h3>{node ? NODE_KINDS[node.data.kind].label : 'Connection'}</h3>
                <button type="button" className="diagram-icon-button" aria-label="Delete selection"
                  onClick={() => node
                    ? updateNodes([{ type: 'remove', id: node.id }])
                    : updateEdges([{ type: 'remove', id: edge.id }])}>
                  <Trash2 size={15} />
                </button>
              </div>
              <label className="diagram-field">
                Label
                <input value={node ? node.data.label : edge.label || ''} maxLength={LABEL_LIMIT}
                  onChange={(event) => node
                    ? updateSelectedNode('label', event.target.value)
                    : setGraph((current) => ({
                        ...current,
                        edges: current.edges.map((item) => item.id === edge.id
                          ? { ...item, label: event.target.value } : item),
                      }))} />
              </label>
              {node && (
                <label className="diagram-field">
                  Notes
                  <textarea rows={2} maxLength={NOTES_LIMIT} value={node.data.notes}
                    onChange={(event) => updateSelectedNode('notes', event.target.value)}
                    placeholder="Behavior or details for the agent" />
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
                  onChange={(event) => setInstructions(event.target.value)}
                  placeholder="For example, use the standard library" />
              </label>
              <div className="diagram-actions">
                <button className="diagram-button diagram-primary" type="submit" disabled={busy || !nodes.length}>
                  <Braces size={16} aria-hidden="true" /> {busy ? 'Generating…' : 'Generate code'}
                </button>
                {busy && <button className="diagram-button" type="button" onClick={stopGeneration}>Stop</button>}
              </div>
            </form>
            {agentError && <p className="diagram-error" role="alert">{agentError}</p>}
            {generation && (
              <div className="diagram-result">
                <div className="diagram-section-title">
                  <h3>Generated code</h3>
                  <span>{CODE_FORMATS[generation.format].label}</span>
                </div>
                {isPrevious && <p className="diagram-model" role="status">The diagram or instructions have changed since this draft.</p>}
                <pre tabIndex={0} aria-label="Generated code"><code>{generation.code}</code></pre>
                <div className="diagram-actions">
                  <button className="diagram-button" type="button" onClick={copyCode}>
                    {copied ? <Check size={15} /> : <Copy size={15} />} {copied ? 'Copied' : 'Copy'}
                  </button>
                  <button className="diagram-button" type="button"
                    onClick={() => onOpenCode(CODE_FORMATS[generation.format].filename, generation.code)}>
                    Open in editor
                  </button>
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
  return (
    <ReactFlowProvider>
      <DiagramEditor {...props} />
    </ReactFlowProvider>
  )
}
