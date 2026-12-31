package config

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// portable is what a move to another computer takes along: no path or port,
// which may be wrong there, and nothing secret, also not an address, which can
// hold a key.
type portable struct {
	ScanInterval    string  `yaml:"scan_interval"`
	CBRCacheMaxGB   float64 `yaml:"cbr_cache_max_gb"`
	ListAllPDFs     bool    `yaml:"list_all_pdfs"`
	ScanFileDelayMs int     `yaml:"scan_file_delay_ms"`
	AutoPipeline    bool    `yaml:"auto_pipeline"`
	ScanQuietHours  string  `yaml:"scan_quiet_hours"`
}

// Portable is the settings for another computer, for TakePortable there.
func (c *Config) Portable() (string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	b, err := yaml.Marshal(portable{c.ScanInterval, c.CBRCacheMaxGB, c.ListAllPDFs, c.ScanFileDelayMs, c.AutoPipeline, c.ScanQuietHours})
	return string(b), err
}

// TakePortable saves the settings of another computer here. "" changes nothing.
func (c *Config) TakePortable(text string) error {
	if text == "" {
		return nil
	}
	c.mu.Lock()
	p := portable{c.ScanInterval, c.CBRCacheMaxGB, c.ListAllPDFs, c.ScanFileDelayMs, c.AutoPipeline, c.ScanQuietHours}
	if err := yaml.Unmarshal([]byte(text), &p); err != nil {
		c.mu.Unlock()
		return fmt.Errorf("reading them: %w", err)
	}
	c.ScanInterval, c.CBRCacheMaxGB, c.ListAllPDFs = p.ScanInterval, p.CBRCacheMaxGB, p.ListAllPDFs
	c.ScanFileDelayMs, c.AutoPipeline = p.ScanFileDelayMs, p.AutoPipeline
	c.ScanQuietHours = p.ScanQuietHours
	c.mu.Unlock()
	return c.Save()
}
