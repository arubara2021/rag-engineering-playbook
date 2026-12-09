# Step 0: Document Intake and Supported Formats

## Purpose of the Intake Stage

The intake stage is the first layer of the retrieval augmented generation pipeline. This layer receives raw files from the user and validates them before any parsing, cleaning, or chunking occurs. The quality of every downstream step depends on the intake layer correctly identifying the file type, enforcing size limits, and routing the document to the appropriate parser.

A naive intake layer accepts any file and sends everything to the same text extractor. This approach fails for enterprise documents because a PDF is not a text file, a spreadsheet is not a paragraph, and an image contains no machine readable characters until optical character recognition is applied. The intake layer must classify the input before the parser sees it.

## File Categories and Supported Extensions

Enterprise RAG systems in 2026 support a wide range of document formats across multiple modalities. The following categories represent the file types that a production intake layer must recognize.

### Text and Portable Documents

These files contain machine readable text and are the simplest to process. The intake layer should accept plain text files with the .txt extension, portable document format files with the .pdf extension, and markdown files with the .md extension. Additional portable formats include .msg for email messages, .org for org mode documents, .rst for reStructuredText, .csv for comma separated values, and .tsv for tab separated values [reference:0].

### Microsoft Office Documents

Office documents are prevalent in enterprise environments and require structural parsing to preserve headings, tables, and lists. Supported extensions include .doc and .docx for word processing documents, .ppt and .pptx for presentations, .xls and .xlsx for spreadsheets, and .rtf for rich text format [reference:1]. The layout parser can detect paragraphs, tables, images, lists, titles, and heading elements within these formats [reference:2].

### Open Document Formats

Open document formats serve as vendor neutral alternatives to proprietary office suites. The intake layer should recognize .odt for text documents, .odp for presentations, and .ods for spreadsheets [reference:3].

### Images and Scanned Documents

Scanned documents and image files contain no machine readable text until optical character recognition is applied. Supported image extensions include .png, .jpeg and .jpg, .tiff, .bmp, and .gif [reference:4]. When a scanned PDF or an image only page is detected, the intake layer must route the file to the OCR parser rather than the digital text parser [reference:5].

### Web and Structured Data Formats

Web pages and structured data files require specialized extraction. Supported extensions include .html and .htm for web pages, .xml for extensible markup language, and .json and .jsonl for JavaScript object notation [reference:6]. The intake layer should also recognize .web for website crawling and .custom for manually configured chunks [reference:7].

### Email and Communication Files

Email archives and communication logs are common in enterprise knowledge bases. The intake layer should accept .eml for email messages and .msg for Microsoft Outlook message files [reference:8].

### Audio and Video Files

Multimodal RAG systems increasingly ingest audio and video content. Supported extensions include .mp3, .ogg, .wav, .flac, .aac, and .m4a for audio files, and .mp4, .avi, .mov, and .mkv for video files [reference:9]. These files require transcription or frame extraction before text based retrieval can occur.

### Ebook and Publication Formats

Electronic books and long form publications use the .epub extension and require chapter aware parsing to preserve reading order [reference:10].

### Code and Technical Files

Technical documentation often includes source code and configuration files. The intake layer should recognize .java, .cs, .py, .js, and .ts extensions for programming languages [reference:11].

## File Size Limits

Every intake layer must enforce size limits to protect downstream systems from resource exhaustion. The exact limits depend on the storage and processing capacity of the deployment. Google Gemini Enterprise applies a ten megabyte limit to Google Workspace documents and markdown files, and a fifty megabyte limit to Microsoft Word documents [reference:12]. The intake layer should reject files that exceed the configured limit and return a clear error message to the user.

## What the Intake Layer Must Decide

The intake layer performs three decisions before passing a file to the parser.

The first decision is file type detection. The intake layer must inspect the file content and extension to determine the true format, because a file with a .pdf extension may actually contain plain text or an image. Mismatched extensions cause parser failures.

The second decision is modality classification. The intake layer must classify the file as text native, scanned, tabular, visual, or mixed. This classification determines whether the file proceeds to a digital parser, an OCR parser, a layout parser, or a multimodal parser [reference:13].

The third decision is routing. Based on the file type and modality, the intake layer assigns the file to the correct parser queue. A PDF with machine readable text goes to the digital parser. A scanned PDF goes to the OCR parser. A spreadsheet goes to a table aware parser. A mixed document that contains text, tables, and images goes to a layout parser that can detect all element types [reference:14].

## Failure Modes the Intake Layer Must Prevent

Silent acceptance of unsupported formats is the most common intake failure. The pipeline accepts a file, the parser returns empty text, and the user receives an answer that ignores the document. The intake layer must reject unsupported formats explicitly rather than passing them silently.

Size limit bypass is the second failure mode. A file that exceeds the configured limit can exhaust memory or disk space during parsing. The intake layer must check the file size before reading the content into memory.

Encoding mismatch is the third failure mode. Files encoded in non UTF eight character sets produce corrupted text that degrades embedding quality. The intake layer should validate the encoding and normalize it to UTF eight before parsing [reference:15].

## Summary

The intake stage is not a passive file receiver. This layer classifies the input by format and modality, enforces size limits, validates encoding, and routes each document to the correct parser. Without a disciplined intake layer, every downstream stage inherits corrupted or incomplete text, and the retrieval system returns answers that appear fluent but are grounded in mangled evidence.