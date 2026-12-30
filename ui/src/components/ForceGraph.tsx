import { useEffect, useRef, useState } from 'react';
import ForceGraph2D from 'react-force-graph-2d';

export interface GraphData { nodes: any[]; links: any[] }

const label = (name: string) => (name.length > 32 ? `${name.slice(0, 31)}…` : name);

// A force graph that fills the width of its box and writes the name of each
// node below it (a phone has no pointer to hover with).
export function ForceGraph({ data, height, linkLabel, onNodeClick }: {
  data: GraphData;
  height: number;
  linkLabel?: string;
  onNodeClick?: (node: any) => void;
}) {
  const box = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const watch = new ResizeObserver(() => setWidth(el.clientWidth));
    watch.observe(el);
    return () => watch.disconnect();
  }, []);

  return (
    <div ref={box} className="w-full" style={{ height }}>
      {width > 0 && (
        <ForceGraph2D
          graphData={data}
          width={width}
          height={height}
          backgroundColor="#0b0c10"
          nodeLabel="name"
          nodeColor="color"
          nodeRelSize={4}
          nodeCanvasObjectMode={() => 'after'}
          nodeCanvasObject={(node: any, ctx, scale) => {
            const size = 11 / scale;
            ctx.font = `${size}px sans-serif`;
            ctx.textAlign = 'center';
            ctx.textBaseline = 'top';
            ctx.fillStyle = '#d1d5db';
            ctx.fillText(label(String(node.name)), node.x, node.y + 4 * Math.sqrt(node.val || 1) + size / 3);
          }}
          linkColor={() => 'rgba(255,255,255,0.3)'}
          linkDirectionalArrowLength={3.5}
          linkDirectionalArrowRelPos={1}
          linkLabel={linkLabel}
          onNodeClick={onNodeClick}
        />
      )}
    </div>
  );
}
