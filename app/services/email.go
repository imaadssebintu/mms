package services

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"html/template"
	"log"
	"mms/app/config"
	"net/smtp"
	"strings"
	"time"
)

// SendEmail sends an HTML email to a single recipient using the configured SMTP settings.
func SendEmail(to, subject, htmlBody string) error {
	smtpConfig := config.AppConfig.SMTP

	// Skip if SMTP is not configured
	if smtpConfig.Host == "" || smtpConfig.Username == "" {
		log.Printf("[EMAIL SKIPPED] SMTP not configured. Would send to %s: %s", to, subject)
		return nil
	}

	auth := smtp.PlainAuth("", smtpConfig.Username, smtpConfig.Password, smtpConfig.Host)

	msg := fmt.Sprintf("To: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n%s",
		to, subject, htmlBody)

	return smtp.SendMail(fmt.Sprintf("%s:%d", smtpConfig.Host, smtpConfig.Port), auth, smtpConfig.From, []string{to}, []byte(msg))
}

// SendTemplatedEmail renders an HTML template and sends it as an email.
func SendTemplatedEmail(to, subject, templatePath string, data interface{}) error {
	tmpl, err := template.ParseFiles(templatePath)
	if err != nil {
		return fmt.Errorf("failed to parse email template: %w", err)
	}

	var body bytes.Buffer
	if err := tmpl.Execute(&body, data); err != nil {
		return fmt.Errorf("failed to execute email template: %w", err)
	}

	return SendEmail(to, subject, body.String())
}

// SendEmailWithAttachment sends an email with an inline HTML body and a file attachment.
func SendEmailWithAttachment(to, subject, htmlBody string, attachmentName string, attachmentData []byte) error {
	smtpConfig := config.AppConfig.SMTP

	if smtpConfig.Host == "" || smtpConfig.Username == "" {
		log.Printf("[EMAIL SKIPPED] SMTP not configured. Would send to %s: %s (attachment: %s, %d bytes)", to, subject, attachmentName, len(attachmentData))
		return nil
	}

	auth := smtp.PlainAuth("", smtpConfig.Username, smtpConfig.Password, smtpConfig.Host)

	// Build multipart MIME message
	boundary := fmt.Sprintf("mms-boundary-%d", makeBoundary())

	encodedAttachment := base64.StdEncoding.EncodeToString(attachmentData)

	// Chunk the base64-encoded attachment into lines of 76 characters
	var attachmentBody strings.Builder
	for i := 0; i < len(encodedAttachment); i += 76 {
		end := i + 76
		if end > len(encodedAttachment) {
			end = len(encodedAttachment)
		}
		attachmentBody.WriteString(encodedAttachment[i:end])
		attachmentBody.WriteString("\r\n")
	}

	msg := fmt.Sprintf("To: %s\r\n"+
		"Subject: %s\r\n"+
		"MIME-Version: 1.0\r\n"+
		"Content-Type: multipart/mixed; boundary=\"%s\"\r\n"+
		"\r\n"+
		"--%s\r\n"+
		"Content-Type: text/html; charset=UTF-8\r\n"+
		"Content-Transfer-Encoding: 7bit\r\n"+
		"\r\n"+
		"%s\r\n"+
		"--%s\r\n"+
		"Content-Type: application/pdf\r\n"+
		"Content-Disposition: attachment; filename=\"%s\"\r\n"+
		"Content-Transfer-Encoding: base64\r\n"+
		"\r\n"+
		"%s\r\n"+
		"--%s--\r\n",
		to, subject, boundary,
		boundary, htmlBody,
		boundary, attachmentName, attachmentBody.String(),
		boundary)

	return smtp.SendMail(fmt.Sprintf("%s:%d", smtpConfig.Host, smtpConfig.Port), auth, smtpConfig.From, []string{to}, []byte(msg))
}

// makeBoundary returns a unique-ish integer for MIME boundaries.
func makeBoundary() int64 {
	return time.Now().UnixNano()
}

// formatCurrencyWithCommas formats a float64 with thousand separators
func formatCurrencyWithCommas(amount float64) string {
	intPart := int64(amount)
	if intPart < 1000 {
		return fmt.Sprintf("UGX %d", intPart)
	}

	// Format with commas
	s := fmt.Sprintf("%d", intPart)
	n := len(s)
	if n <= 3 {
		return fmt.Sprintf("UGX %s", s)
	}

	var result []byte
	for i, c := range s {
		if i > 0 && (n-i)%3 == 0 {
			result = append(result, ',')
		}
		result = append(result, byte(c))
	}
	return fmt.Sprintf("UGX %s", string(result))
}
