package api

func (c *Core) storiesChanged() {
	c.publish(map[string]any{"type": "graph.stories.changed"})
}
