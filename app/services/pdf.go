package services

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/cdproto/page"
)

// GeneratePDFFromHTML converts an HTML string to PDF bytes using headless Chrome.
func GeneratePDFFromHTML(htmlContent string) ([]byte, error) {
	// Write HTML to a temp file so Chrome can load it via file://
	tmpDir, err := os.MkdirTemp("", "mms-pdf-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	htmlPath := filepath.Join(tmpDir, "agreement.html")
	if err := os.WriteFile(htmlPath, []byte(htmlContent), 0644); err != nil {
		return nil, fmt.Errorf("failed to write temp HTML: %w", err)
	}

	// Create a context with headless Chrome
	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(),
		append(chromedp.DefaultExecAllocatorOptions[:],
			chromedp.Flag("headless", true),
			chromedp.Flag("disable-gpu", true),
			chromedp.Flag("no-sandbox", true),
			chromedp.Flag("disable-dev-shm-usage", true),
		)...,
	)
	defer allocCancel()

	ctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	// Give Chrome time to start
	ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// Navigate to the file and generate PDF
	fileURL := "file://" + filepath.ToSlash(htmlPath)
	var pdfBuf []byte

	err = chromedp.Run(ctx,
		chromedp.Navigate(fileURL),
		chromedp.ActionFunc(func(ctx context.Context) error {
			var err error
			pdfBuf, _, err = page.PrintToPDF().
				WithPrintBackground(true).
				WithPreferCSSPageSize(true).
				WithMarginTop(0.4).
				WithMarginBottom(0.4).
				WithMarginLeft(0.4).
				WithMarginRight(0.4).
				Do(ctx)
			return err
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to generate PDF: %w", err)
	}

	if len(pdfBuf) == 0 {
		return nil, fmt.Errorf("generated PDF is empty")
	}

	log.Printf("[PDF] Generated agreement PDF (%d bytes)", len(pdfBuf))
	return pdfBuf, nil
}
