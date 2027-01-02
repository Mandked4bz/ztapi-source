// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/support"
	"github.com/QuantumNous/new-api/support/bridgeapi"
)

type Bridge interface {
	Execute(context.Context, bridgeapi.Request) (bridgeapi.Result, error)
}

type Config struct {
	AISpool                      string
	SupportActions               bool
	GrayChatID                   int64
	GrayProvider                 support.Provider
	GrayChannelID                int
	GrayModel, GraySupplier      string
	LocalOCR                     func(context.Context, *support.ImageInput) (string, error)
	Bridge                       Bridge
	BindingKey                   []byte
	OwnerID, BotID               int64
	BotUsername                  string
	ChannelID                    int
	Model, Supplier, Environment string
	VisionEnabled                bool
	Now                          func() time.Time
	AdmitWrite                   func() error
	PollLog                      func(PollEvent)
}

type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	Username  string `json:"username,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
}
type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}
type Entity struct {
	Type   string `json:"type"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
	User   *User  `json:"user,omitempty"`
}
type PhotoSize struct {
	FileID        string `json:"file_id"`
	FileSize      int64  `json:"file_size"`
	Width, Height int
}
type Document struct {
	FileName string `json:"file_name"`
	FileID   string `json:"file_id"`
	MIMEType string `json:"mime_type"`
	FileSize int64  `json:"file_size"`
}
type Message struct {
	MediaGroupID    string      `json:"media_group_id,omitempty"`
	Audio           *struct{}   `json:"audio,omitempty"`
	Voice           *struct{}   `json:"voice,omitempty"`
	Video           *struct{}   `json:"video,omitempty"`
	Animation       *struct{}   `json:"animation,omitempty"`
	Sticker         *struct{}   `json:"sticker,omitempty"`
	MessageID       int         `json:"message_id"`
	MessageThreadID int         `json:"message_thread_id"`
	Date            int64       `json:"date"`
	Chat            Chat        `json:"chat"`
	From            *User       `json:"from"`
	Text            string      `json:"text"`
	Caption         string      `json:"caption"`
	Entities        []Entity    `json:"entities"`
	CaptionEntities []Entity    `json:"caption_entities"`
	ReplyToMessage  *Message    `json:"reply_to_message,omitempty"`
	Photo           []PhotoSize `json:"photo,omitempty"`
	Document        *Document   `json:"document,omitempty"`
	NewChatMembers  []User      `json:"new_chat_members,omitempty"`
}
type CallbackQuery struct {
	ID      string   `json:"id"`
	Data    string   `json:"data"`
	Message *Message `json:"message"`
	From    User     `json:"from"`
}
type Update struct {
	Callback *CallbackQuery `json:"callback_query,omitempty"`
	UpdateID int64          `json:"update_id"`
	Message  *Message       `json:"message,omitempty"`
}

type APIError struct {
	HTTPStatus        int
	Code              int
	RetryAfter        time.Duration
	Category          string
	Rejected          bool
	ExplicitRejection bool
}

func (e *APIError) Error() string { return "telegram API request failed" }
