export const GRAPH_DRAG_THRESHOLD = 4;

export interface GraphView {
  x: number;
  y: number;
  zoom: number;
}

export function zoomGraphAround(view: GraphView, point: { x: number; y: number }, zoom: number): GraphView {
  const factor = zoom / view.zoom;
  return {
    zoom,
    x: point.x - (point.x - view.x) * factor,
    y: point.y - (point.y - view.y) * factor,
  };
}
